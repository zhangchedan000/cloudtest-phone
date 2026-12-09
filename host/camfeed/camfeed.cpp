// prism-phone 摄像头喂帧注入器（camfeed）。
//
// 目的：让云手机的摄像头预览/拍照/录像显示「我们指定的画面」（图片/视频帧），
// 而不是模拟器那个程序现画的积木房子测试场景——效果对标魔云藤的 fkcam。
//
// 原理（踩坑见 docs/踩坑记录.md「摄像头喂帧」）：
//   谷歌模拟器摄像头 HAL（libgooglecamerahwl_impl.so）逐像素取颜色，全走
//   android::EmulatedScene 这三个导出函数：
//     - SetReadoutPixel(x,y)        设定当前读出像素（预览每行调一次 (0,y)）
//     - GetPixelElectrons()         返回当前像素的「电子数」数组，然后内部 x++
//     - GetPixelElectronsColumn()   旋转/录像列优先路径，返回后内部 y++
//   这个预编译 .so 用 PLT 调自己这几个符号（BIND_NOW 但没 -Bsymbolic，经 readelf
//   核实可被抢占）。注入方式不是 LD_PRELOAD——摄像头 provider 是 AT_SECURE 进程
//   （.rc 带 capabilities + user system），bionic 对它忽略 LD_PRELOAD。改用：本 .so 编译时
//   带 -z global（DF_1_GLOBAL），再用 patchelf 把它加成 provider 启动必载的 libgooglecamerahal.so
//   的 DT_NEEDED；开机随之加载、DF_1_GLOBAL 让符号进「全局组」，就抢占了后 dlopen 的 impl 的三函数。
//   我们完全自己产出像素电子数，不碰原 EmulatedScene 对象内部（只拿 this 当分表键）。
//
//   下游换算（见 AOSP EmulatedSensor.cpp，已核实）：
//     out8 = min(255, electrons * scale64x / 64)        // 预览(RGB)路径，无 gamma
//     YUV 路径再 clamp 到 kSaturationPoint 后过 GammaTable
//   scale64x = 64 * total_gain * 255 / max_raw_value，随 AE 增益运行时变。
//   所以「电子数 → 目标 8bit 颜色」不是定值映射：我们按一个可调的线性系数喂，
//   绝对亮度交给 AE 自适应（和 fkcam 一样）。系数用环境变量 PP_CAM_GAINMUL/DIV 调。
//
// 两种模式（开机由 provider .rc 的 setenv 选）：
//   1) 纯色验证模式：PP_CAM_SOLID=RRGGBB（十六进制），整屏纯色。验证整条注入链
//      通不通（不依赖坐标，必过）。
//   2) 读帧模式（默认）：读 PP_CAM_FRAME 指向的帧文件（默认
//      /data/vendor/pp_camfeed/frame.ppcf），格式见 FrameHeader。管家往这个文件写图/视频帧。
//
// 刻意不用 C++ STL / libc++：本库被 LD_PRELOAD 进别人的进程，自带一套 libc++ 会和进程里的
// 冲突。只用 libc + pthread + liblog，-nostdlib++ 直接编（和 host/nfc 一个套路）。
//
// 编译：host/build-camfeed-hal.sh（系统 clang + NDK sysroot，arm64）。
// 入镜像：host/build-camfeed-image.sh（放 /vendor/lib64 + patchelf 把它加成 libgooglecamerahal.so 的 NEEDED + SELinux 打标签）。

#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <fcntl.h>
#include <unistd.h>
#include <pthread.h>
#include <dlfcn.h>
#include <sys/stat.h>

#ifdef PP_HAVE_LOG
#include <android/log.h>
#define LOGI(...) __android_log_print(ANDROID_LOG_INFO, "cam_scene_ext", __VA_ARGS__)
#else
#define LOGI(...) ((void)0)
#endif

namespace {

// EmulatedScene::ColorChannels（AOSP）：R=0,Gr,Gb,B,Y,Cb,Cr,NUM_CHANNELS=7。
// 下游只读 R/Gr/Gb/B（0..3），我们返回 8 个保险。
enum { CH_R = 0, CH_GR = 1, CH_GB = 2, CH_B = 3, CH_N = 8 };

// 帧文件头：magic 'PPCF' + 宽高 + 格式(0=RGBA8888) + 这帧对应的传感器全分辨率
// （管家把图缩放到传感器全分辨率再写，省得我们在这里猜 full_res）。
struct FrameHeader {
  uint32_t magic;      // kMagic
  uint32_t width;      // 帧像素宽
  uint32_t height;     // 帧像素高
  uint32_t fmt;        // 0 = RGBA8888（每像素 4 字节 R,G,B,A）
  uint32_t sensor_w;   // 传感器 full_res 宽（坐标映射用）
  uint32_t sensor_h;   // 传感器 full_res 高
  uint32_t seq;        // 帧序号，管家每写一帧自增
  uint32_t reserved;
};
const uint32_t kMagic = 0x46435050u; // "PPCF"

// ---- 配置（环境变量，开机定一次）----
bool     g_solid = false;
uint32_t g_solid_r = 0, g_solid_g = 0, g_solid_b = 0;
char     g_frame_path[256] = "/data/vendor/pp_camfeed/frame.ppcf";
uint32_t g_gain_mul = 16, g_gain_div = 1;
uint32_t g_fb_sensor_w = 1856, g_fb_sensor_h = 1392;

pthread_once_t g_init_once = PTHREAD_ONCE_INIT;

// 原 EmulatedScene 实现（dlsym RTLD_NEXT），「被动」模式下原样委托，默认行为不变。
typedef void (*set_fn)(void* self, int x, int y);
typedef const uint32_t* (*get_fn)(void* self);
set_fn g_orig_set = 0;
get_fn g_orig_get = 0;
get_fn g_orig_get_col = 0;

// 运行模式：0=被动(委托原实现，默认摄像头画面不变) 1=纯色验证 2=读帧。
// 没配 PP_CAM_SOLID 且帧文件不存在时就待在 0；管家写上帧文件后周期检查切到 2。
int g_mode = 0;

uint32_t env_u32(const char* k, uint32_t def) {
  const char* v = getenv(k);
  if (!v || !*v) return def;
  char* end = 0;
  unsigned long n = strtoul(v, &end, 10);
  return end == v ? def : (uint32_t)n;
}

void init_config() {
  // 拿原实现指针（被动模式委托用）。impl.so 多半是 RTLD_LOCAL dlopen 进来的，不在全局符号域，
  // 所以 RTLD_NEXT 未必找得到 → 先用 RTLD_NOLOAD 拿它的句柄（此刻我们正跑在它里面，必已加载）再 dlsym；
  // 拿不到再退回 RTLD_NEXT。都拿不到就只能主动产画面。
  void* h = dlopen("libgooglecamerahwl_impl.so", RTLD_NOLOAD | RTLD_NOW);
  const char* SYM_SET = "_ZN7android13EmulatedScene15SetReadoutPixelEii";
  const char* SYM_GET = "_ZN7android13EmulatedScene17GetPixelElectronsEv";
  const char* SYM_COL = "_ZN7android13EmulatedScene23GetPixelElectronsColumnEv";
  if (h) {
    g_orig_set     = (set_fn)dlsym(h, SYM_SET);
    g_orig_get     = (get_fn)dlsym(h, SYM_GET);
    g_orig_get_col = (get_fn)dlsym(h, SYM_COL);
  }
  if (!g_orig_get) {
    g_orig_set     = (set_fn)dlsym(RTLD_NEXT, SYM_SET);
    g_orig_get     = (get_fn)dlsym(RTLD_NEXT, SYM_GET);
    g_orig_get_col = (get_fn)dlsym(RTLD_NEXT, SYM_COL);
  }
  LOGI("orig set=%p get=%p col=%p (h=%p)", (void*)g_orig_set, (void*)g_orig_get, (void*)g_orig_get_col, h);
  const char* solid = getenv("PP_CAM_SOLID");
  if (solid && *solid) {
    unsigned long n = strtoul(solid, 0, 16);
    g_solid = true;
    g_solid_r = (n >> 16) & 0xff;
    g_solid_g = (n >> 8) & 0xff;
    g_solid_b = n & 0xff;
    g_mode = 1;
    LOGI("solid mode #%06lx", n & 0xffffff);
  }
  // 没有原实现又没纯色 → 只能主动走读帧（否则画面会丢）。
  if (!g_orig_get && g_mode == 0) g_mode = 2;
  const char* fp = getenv("PP_CAM_FRAME");
  if (fp && *fp) { strncpy(g_frame_path, fp, sizeof(g_frame_path) - 1); g_frame_path[sizeof(g_frame_path)-1]=0; }
  g_gain_mul = env_u32("PP_CAM_GAINMUL", g_gain_mul);
  g_gain_div = env_u32("PP_CAM_GAINDIV", g_gain_div);
  if (g_gain_div == 0) g_gain_div = 1;
  g_fb_sensor_w = env_u32("PP_CAM_SENSORW", g_fb_sensor_w);
  g_fb_sensor_h = env_u32("PP_CAM_SENSORH", g_fb_sensor_h);
  LOGI("camfeed init: frame=%s gain=%u/%u", g_frame_path, g_gain_mul, g_gain_div);
}

// ---- 帧缓存 ----
pthread_mutex_t g_frame_mu = PTHREAD_MUTEX_INITIALIZER;
uint8_t* g_rgba = 0;
uint32_t g_fw = 0, g_fh = 0, g_fsw = 0, g_fsh = 0, g_fseq = 0;
uint64_t g_calls = 0;

// 检查/加载帧文件（持 g_frame_mu）。返回当前是否有可用帧。
// 文件打不开 = 用户没配自定义画面 → 丢掉旧帧（下游会回到委托原实现）。
// 打得开但正写一半（parse 失败）→ 保留旧帧，不闪。
bool ensure_frame_locked() {
  int fd = open(g_frame_path, O_RDONLY | O_CLOEXEC);
  if (fd < 0) {                 // 没配：清掉
    if (g_rgba) { free(g_rgba); g_rgba = 0; g_fseq = 0; }
    return false;
  }
  struct stat st;
  if (fstat(fd, &st) != 0 || (size_t)st.st_size < sizeof(FrameHeader)) { close(fd); return g_rgba != 0; }
  FrameHeader hdr;
  if (read(fd, &hdr, sizeof(hdr)) != (ssize_t)sizeof(hdr) || hdr.magic != kMagic) { close(fd); return g_rgba != 0; }
  if (hdr.fmt != 0 || hdr.width == 0 || hdr.height == 0) { close(fd); return g_rgba != 0; }
  size_t px = (size_t)hdr.width * hdr.height * 4;
  if ((size_t)st.st_size < sizeof(FrameHeader) + px) { close(fd); return g_rgba != 0; }
  if (hdr.seq == g_fseq && g_rgba) { close(fd); return true; } // 没换帧
  uint8_t* buf = (uint8_t*)malloc(px);
  if (!buf) { close(fd); return g_rgba != 0; }
  ssize_t got = pread(fd, buf, px, sizeof(FrameHeader));
  close(fd);
  if (got != (ssize_t)px) { free(buf); return g_rgba != 0; }
  free(g_rgba);
  g_rgba = buf; g_fw = hdr.width; g_fh = hdr.height;
  g_fsw = hdr.sensor_w ? hdr.sensor_w : g_fb_sensor_w;
  g_fsh = hdr.sensor_h ? hdr.sensor_h : g_fb_sensor_h;
  g_fseq = hdr.seq;
  LOGI("frame %ux%u sensor %ux%u seq=%u", g_fw, g_fh, g_fsw, g_fsh, g_fseq);
  return true;
}

// 周期刷新运行模式：纯色模式(1)不动；否则按帧文件在不在，在 2(读帧)/0(委托) 之间切。
void poll_mode() {
  if (g_solid) return;              // 纯色固定 mode 1
  if (!g_orig_get) { g_mode = 2; return; } // 没原实现只能主动
  pthread_mutex_lock(&g_frame_mu);
  bool have = ensure_frame_locked();
  pthread_mutex_unlock(&g_frame_mu);
  g_mode = have ? 2 : 0;
}

// ---- 每个 EmulatedScene 实例的读出游标（定长表，按 this 分）----
struct Cursor { const void* self; int x, y; bool used; };
const int kMaxCursors = 8;
Cursor g_cursors[kMaxCursors];
pthread_mutex_t g_cur_mu = PTHREAD_MUTEX_INITIALIZER;

Cursor* cursor_for_locked(const void* self) {
  int free_slot = -1;
  for (int i = 0; i < kMaxCursors; i++) {
    if (g_cursors[i].used && g_cursors[i].self == self) return &g_cursors[i];
    if (!g_cursors[i].used && free_slot < 0) free_slot = i;
  }
  if (free_slot < 0) free_slot = 0; // 满了就复用 0 槽（正常最多两个摄像头）
  g_cursors[free_slot].self = self;
  g_cursors[free_slot].x = 0;
  g_cursors[free_slot].y = 0;
  g_cursors[free_slot].used = true;
  return &g_cursors[free_slot];
}

inline uint32_t to_electrons(uint32_t v8) {
  uint64_t e = (uint64_t)v8 * g_gain_mul / g_gain_div;
  if (e > 0x3fffff) e = 0x3fffff; // 封顶 ~4e6，避免下游 *scale64x 溢出 uint32
  return (uint32_t)e;
}

const uint32_t* electrons_at(int x, int y) {
  static __thread uint32_t buf[CH_N];
  uint32_t r = 0, g = 0, b = 0;
  if (g_solid) {
    r = g_solid_r; g = g_solid_g; b = g_solid_b;
  } else {
    pthread_mutex_lock(&g_frame_mu);
    if (g_rgba && g_fw && g_fh) {
      uint32_t sw = g_fsw ? g_fsw : g_fb_sensor_w;
      uint32_t sh = g_fsh ? g_fsh : g_fb_sensor_h;
      uint32_t ux = sw ? (uint32_t)((uint64_t)(x < 0 ? 0 : x) * g_fw / sw) : 0;
      uint32_t uy = sh ? (uint32_t)((uint64_t)(y < 0 ? 0 : y) * g_fh / sh) : 0;
      if (ux >= g_fw) ux = g_fw - 1;
      if (uy >= g_fh) uy = g_fh - 1;
      const uint8_t* p = g_rgba + ((size_t)uy * g_fw + ux) * 4;
      r = p[0]; g = p[1]; b = p[2];
    } else {
      r = g = b = 128; // 读不到帧给中性灰，别黑屏
    }
    pthread_mutex_unlock(&g_frame_mu);
  }
  uint32_t er = to_electrons(r), eg = to_electrons(g), eb = to_electrons(b);
  buf[CH_R] = er; buf[CH_GR] = eg; buf[CH_GB] = eg; buf[CH_B] = eb;
  buf[4] = eg; buf[5] = 0; buf[6] = 0; buf[7] = 0;
  return buf;
}

} // namespace

// ================= 被 LD_PRELOAD 抢占的三个符号 =================
// 用最小类骨架产出正确的 C++ mangled 名；只拿 this 当分表键，不碰其内部布局。
// 默认可见性（不加 -fvisibility=hidden），这样符号在 dynsym 里是 GLOBAL DEFAULT、能被抢占。
namespace android {
class EmulatedScene {
 public:
  void SetReadoutPixel(int x, int y);
  const uint32_t* GetPixelElectrons();
  const uint32_t* GetPixelElectronsColumn();
};

void EmulatedScene::SetReadoutPixel(int x, int y) {
  pthread_once(&g_init_once, init_config);
  // SetReadoutPixel 调用频率低（预览每行一次），在这里周期刷新模式（每 64 次一刷 + 首次）。
  uint32_t n = __atomic_fetch_add(&g_calls, 1, __ATOMIC_RELAXED);
  if ((n & 63) == 0) poll_mode();
  if (g_mode == 0) { if (g_orig_set) g_orig_set(this, x, y); return; } // 被动：委托原实现
  pthread_mutex_lock(&g_cur_mu);
  Cursor* c = cursor_for_locked(this);
  c->x = x; c->y = y;
  pthread_mutex_unlock(&g_cur_mu);
}

const uint32_t* EmulatedScene::GetPixelElectrons() {
  if (g_mode == 0 && g_orig_get) return g_orig_get(this); // 被动：委托原实现
  pthread_mutex_lock(&g_cur_mu);
  Cursor* c = cursor_for_locked(this);
  int x = c->x, y = c->y;
  c->x = x + 1; // 和原实现一致：读完行内 x 前进
  pthread_mutex_unlock(&g_cur_mu);
  return electrons_at(x, y);
}

const uint32_t* EmulatedScene::GetPixelElectronsColumn() {
  if (g_mode == 0 && g_orig_get_col) return g_orig_get_col(this); // 被动：委托原实现
  pthread_mutex_lock(&g_cur_mu);
  Cursor* c = cursor_for_locked(this);
  int x = c->x, y = c->y;
  c->y = y + 1; // 列优先路径：y 前进
  pthread_mutex_unlock(&g_cur_mu);
  return electrons_at(x, y);
}
} // namespace android
