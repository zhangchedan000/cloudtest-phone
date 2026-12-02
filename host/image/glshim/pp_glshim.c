// SPDX-License-Identifier: Apache-2.0
/*
 * pp_glshim：伪装档机型的 GLES 转接库（2026-11-24）。
 *
 * 安卓的 EGL 加载器按 ro.hardware.egl / ro.board.platform 找 /vendor/lib64/egl/libGLES_<名>.so。伪装档机型的名字
 * （adreno、meow、pineapple…）指向这个库；它再打开板子真正的驱动 libGLES_mali.so，所有调用原样转过去，只改这几个：
 *   glGetString(GL_VENDOR / GL_RENDERER / GL_VERSION / GL_SHADING_LANGUAGE_VERSION / GL_EXTENSIONS)
 *   glGetStringi(GL_EXTENSIONS, i)、glGetIntegerv(GL_NUM_EXTENSIONS)
 * 返回机型包里录的真机值（显卡厂商、显卡名、驱动版本串）。扩展列表只报「真机有、板子驱动也真支持」的那些
 * （按真机的顺序）：全报真机的会让 Skia / Chrome 用上 Mali 没有的扩展（实测 GL_NV_shader_noperspective_interpolation
 * 着色器编译失败 → 整个界面黑屏，2026-11-24）。代价是扩展列表比真机少几项（高通专有的那些）。
 * 机型包没录扩展列表（只有显卡名 / 版本的）：扩展原样透传真驱动的。
 *
 * 加载器的规矩：先 dlsym 驱动里的函数，没有就问驱动的 eglGetProcAddress。所以这里只导出 eglGetProcAddress 和要改的
 * 那几个 gl 函数，其余全部经 eglGetProcAddress 转给真驱动。真机扩展里有、Mali 驱动没有的函数，返回一个什么都不做
 * 的空函数（不然 Skia 等按扩展列表取函数取不到，会认为 GL 接口不完整、建不起绘图上下文）。
 *
 * 每台手机的真机值由管家写进下面的 cfg 区（找 "PPGLCFG1" 标记，后面依次是：1 字节开关、厂商、显卡名、版本串、
 * GLSL 版本串、扩展列表，各以 \0 结尾），写好的这份再挂到手机里对应的文件名上。cfg 没写（开关为 0）时完全透传。
 * 显示服务 surfaceflinger 不伪装（App 看不到它的显卡信息；按假扩展走它可能走错路径）。
 *
 * 不用 NDK：自己声明用到的几个 libc / libdl 函数，链接时用同名的空壳库（见 build.sh）。
 */
typedef unsigned int GLenum;
typedef unsigned int GLuint;
typedef int GLint;
typedef int GLsizei;
typedef unsigned char GLubyte;
typedef void (*fn_t)(void);

extern void *dlopen(const char *path, int flags);
extern void *dlsym(void *handle, const char *name);
extern int open(const char *path, int flags, ...);
extern long read(int fd, void *buf, unsigned long n);
extern int close(int fd);

#define RTLD_NOW 2
#define GL_VENDOR 0x1F00
#define GL_RENDERER 0x1F01
#define GL_VERSION 0x1F02
#define GL_EXTENSIONS 0x1F03
#define GL_SHADING_LANGUAGE_VERSION 0x8B8C
#define GL_NUM_EXTENSIONS 0x821D

/* 真驱动挂到中性名的隐藏点文件 .glreal.so（原来直接 dlopen libGLES_mali.so，App 读自己的 /proc/self/maps
 * 就看到「mali」——一台号称 Adreno 的机器 maps 里有 mali 就露馅，踩坑 #157 补充）。照 Vulkan 的 .vkreal.so 做法。 */
#ifdef __LP64__
#define REAL_DRIVER "/vendor/lib64/egl/.glreal.so"
#else
#define REAL_DRIVER "/vendor/lib/egl/.glreal.so"
#endif

#define EXPORT __attribute__((visibility("default")))
#define CFG_SIZE 32768
#define MAX_EXT 1024

/* 管家改写的区域：开头 8 字节标记，后面是开关 + 5 个字符串。volatile：别让编译器把内容当常量折叠掉 */
__attribute__((used, aligned(16))) volatile char pp_glshim_cfg[CFG_SIZE] = "PPGLCFG1";

/* glReadPixels 扰动配置（和显卡名伪装解耦，单独一块）：标记(8) 开关(1) 每台独立种子(4 小端)。
 * 板子上所有手机共用同一块 Mali GPU，canvas / WebGL 指纹（读回像素哈希）会一模一样 → 多台被关联到一起。
 * 做法：glReadPixels 读回后，按「像素坐标 + 每台种子」确定性地翻极少数像素的最低位（约 1/64，只 RGB 不动 A），
 * 肉眼看不出、不影响功能，但指纹哈希每台不同、且同一台每次一样（稳定，不是每次随机——随机本身也是破绽）。
 * 只对 App 生效（进程名像包名：含'.'、不以'/'开头），系统进程 / surfaceflinger / 投屏截图不碰。开关为 0 时完全透传。 */
__attribute__((used, aligned(16))) volatile char pp_glpert_cfg[16] = "PPGLPERT";
static int pert_on;
static unsigned pert_seed;
static int is_app_proc; /* 1 = 进程名像 App 包名，才扰动 */
static void (*real_readPixels)(GLint, GLint, GLsizei, GLsizei, GLenum, GLenum, void *);

#define GL_RGBA 0x1908
#define GL_UNSIGNED_BYTE 0x1401

static int inited;
static int spoof;
static void *real;
static fn_t (*real_gpa)(const char *);
static const GLubyte *(*real_getString)(GLenum);
static const GLubyte *(*real_getStringi)(GLenum, GLuint);
static void (*real_getIntegerv)(GLenum, GLint *);

static char buf[CFG_SIZE];      /* cfg 拷出来的字符串 */
static char extbuf[CFG_SIZE];   /* 扩展列表拆成一个个（glGetStringi 用） */
static const char *s_vendor, *s_renderer, *s_version, *s_glsl, *s_fake_exts;
static const char *ext_list[MAX_EXT];   /* 过滤后的扩展（glGetStringi 用） */
static int ext_n;
static char extstr[CFG_SIZE];           /* 过滤后的扩展，空格隔开（glGetString(GL_EXTENSIONS) 用） */
static int ext_ready;                   /* 0 没做 1 正在做 2 做好了：要在有 GL 上下文的时候才能问真驱动 */

static int str_eq(const char *a, const char *b) {
	while (*a && *a == *b) a++, b++;
	return *a == *b;
}

static int ends_with(const char *s, const char *suf) {
	const char *a = s, *b = suf;
	while (*a) a++;
	while (*b) b++;
	while (b > suf && a > s) {
		if (*--a != *--b) return 0;
	}
	return b == suf;
}

static int is_surfaceflinger(void) {
	char cmd[256];
	int fd = open("/proc/self/cmdline", 0);
	if (fd < 0) return 0;
	long n = read(fd, cmd, sizeof(cmd) - 1);
	close(fd);
	if (n <= 0) return 0;
	cmd[n] = 0;
	return ends_with(cmd, "surfaceflinger");
}

/* 进程名像 App 包名吗（含 '.'、不以 '/' 开头、不是 system_server）：只有 App 才做 glReadPixels 扰动，
 * 系统进程 / 原生守护（/system/bin/*、surfaceflinger、system_server）、投屏截图都不碰。 */
static int proc_is_app(void) {
	char cmd[256];
	int fd = open("/proc/self/cmdline", 0);
	if (fd < 0) return 0;
	long n = read(fd, cmd, sizeof(cmd) - 1);
	close(fd);
	if (n <= 0) return 0;
	cmd[n] = 0;
	if (cmd[0] == '/') return 0;                 /* /system/bin/... 原生进程 */
	if (str_eq(cmd, "system_server")) return 0;
	int dot = 0;
	for (int i = 0; cmd[i] && i < 256; i++) {
		if (cmd[i] == '.') dot = 1;
		if (cmd[i] == ' ') break;                /* 只看第一段 */
	}
	return dot;                                  /* com.xxx.yyy 这类才算 App */
}

/* 32 位整数散列（murmur 终混合变体），用来按坐标+种子确定性地挑要翻位的像素和通道 */
static unsigned hash32(unsigned x) {
	x ^= x >> 16; x *= 0x7feb352du;
	x ^= x >> 15; x *= 0x846ca68bu;
	x ^= x >> 16;
	return x;
}

/* 对 RGBA8 读回缓冲做极微扰动：按「绝对像素坐标 + 种子」散列，约 1/64 的像素翻某个 RGB 通道的最低位。
 * 确定性（同坐标同种子永远同结果）→ 指纹稳定；换种子（换手机）结果不同 → 指纹解关联。改动 ≤1 LSB、不碰 A。*/
static void perturb_rgba(unsigned char *p, GLint x0, GLint y0, GLsizei w, GLsizei h, unsigned seed) {
	for (GLsizei row = 0; row < h; row++) {
		for (GLsizei col = 0; col < w; col++) {
			unsigned px = (unsigned)(x0 + col) * 73856093u;
			unsigned py = (unsigned)(y0 + row) * 19349663u;
			unsigned hv = hash32(seed ^ hash32(px ^ py));
			if ((hv & 0x3f) == 0) {                 /* 约 1/64 像素 */
				unsigned ch = (hv >> 6) % 3u;        /* 只动 R/G/B，不动 A */
				unsigned long idx = ((unsigned long)row * (unsigned)w + col) * 4u + ch;
				p[idx] ^= 1u;                        /* 翻最低位，肉眼不可见 */
			}
		}
	}
}

static void init(void) {
	if (__atomic_load_n(&inited, __ATOMIC_ACQUIRE)) return;
	real = dlopen(REAL_DRIVER, RTLD_NOW);
	if (real) {
		real_gpa = (fn_t(*)(const char *))dlsym(real, "eglGetProcAddress");
		real_getString = (const GLubyte *(*)(GLenum))dlsym(real, "glGetString");
		real_getStringi = (const GLubyte *(*)(GLenum, GLuint))dlsym(real, "glGetStringi");
		real_getIntegerv = (void (*)(GLenum, GLint *))dlsym(real, "glGetIntegerv");
		if (!real_getStringi && real_gpa) real_getStringi = (const GLubyte *(*)(GLenum, GLuint))real_gpa("glGetStringi");
		real_readPixels = (void (*)(GLint, GLint, GLsizei, GLsizei, GLenum, GLenum, void *))dlsym(real, "glReadPixels");
		if (!real_readPixels && real_gpa) real_readPixels = (void (*)(GLint, GLint, GLsizei, GLsizei, GLenum, GLenum, void *))real_gpa("glReadPixels");
	}
	/* glReadPixels 扰动配置：标记(8) 开关(1) 种子(4 小端)。只对 App 生效。 */
	if (pp_glpert_cfg[8] == 1) {
		pert_seed = (unsigned)(unsigned char)pp_glpert_cfg[9] | ((unsigned)(unsigned char)pp_glpert_cfg[10] << 8)
			| ((unsigned)(unsigned char)pp_glpert_cfg[11] << 16) | ((unsigned)(unsigned char)pp_glpert_cfg[12] << 24);
		is_app_proc = proc_is_app();
		pert_on = is_app_proc && pert_seed != 0;
	}
	/* cfg：标记(8) 开关(1) 厂商\0 显卡名\0 版本\0 GLSL\0 扩展\0 */
	int on = pp_glshim_cfg[8] == 1;
	if (on && !is_surfaceflinger()) {
		int i;
		for (i = 0; i < CFG_SIZE - 9; i++) buf[i] = pp_glshim_cfg[9 + i];
		buf[CFG_SIZE - 10] = 0;
		const char *f[5];
		int k = 0, p = 0;
		while (k < 5 && p < CFG_SIZE - 9) {
			f[k++] = buf + p;
			while (p < CFG_SIZE - 9 && buf[p]) p++;
			p++;
		}
		if (k == 5 && *f[1]) {
			s_vendor = f[0], s_renderer = f[1], s_version = f[2], s_glsl = f[3], s_fake_exts = f[4];
			spoof = 1;
		}
	}
	__atomic_store_n(&inited, 1, __ATOMIC_RELEASE);
}

/* tok（长度 n）在空格隔开的列表 list 里吗 */
static int has_token(const char *list, const char *tok, int n) {
	const char *p = list;
	while (p && *p) {
		while (*p == ' ') p++;
		const char *q = p;
		while (*q && *q != ' ') q++;
		if (q - p == n) {
			int i = 0;
			while (i < n && p[i] == tok[i]) i++;
			if (i == n) return 1;
		}
		p = q;
	}
	return 0;
}

/* 过滤后的扩展列表：真机列表里、真驱动也有的（按真机顺序）。第一次问扩展时做（那时一定有 GL 上下文） */
static void build_exts(void) {
	int expect = 0;
	if (__atomic_load_n(&ext_ready, __ATOMIC_ACQUIRE) == 2) return;
	if (!__atomic_compare_exchange_n(&ext_ready, &expect, 1, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE)) {
		while (__atomic_load_n(&ext_ready, __ATOMIC_ACQUIRE) != 2) {}
		return;
	}
	const char *realx = real_getString ? (const char *)real_getString(GL_EXTENSIONS) : 0;
	int j = 0, q = 0, w = 0;
	while (s_fake_exts[j]) {
		while (s_fake_exts[j] == ' ') j++;
		if (!s_fake_exts[j]) break;
		int st = j;
		while (s_fake_exts[j] && s_fake_exts[j] != ' ') j++;
		int n = j - st;
		if (!realx || !has_token(realx, s_fake_exts + st, n)) continue;
		if (q + n + 2 >= CFG_SIZE || w + n + 2 >= CFG_SIZE || ext_n >= MAX_EXT) break;
		ext_list[ext_n++] = extbuf + q;
		for (int k = 0; k < n; k++) extbuf[q++] = s_fake_exts[st + k];
		extbuf[q++] = 0;
		if (w) extstr[w++] = ' ';
		for (int k = 0; k < n; k++) extstr[w++] = s_fake_exts[st + k];
	}
	extstr[w] = 0;
	__atomic_store_n(&ext_ready, 2, __ATOMIC_RELEASE);
}

EXPORT const GLubyte *glGetString(GLenum name) {
	init();
	if (spoof) {
		switch (name) {
		case GL_VENDOR: return (const GLubyte *)s_vendor;
		case GL_RENDERER: return (const GLubyte *)s_renderer;
		case GL_VERSION: if (*s_version) return (const GLubyte *)s_version; break;
		case GL_SHADING_LANGUAGE_VERSION: if (*s_glsl) return (const GLubyte *)s_glsl; break;
		case GL_EXTENSIONS: if (*s_fake_exts) { build_exts(); return (const GLubyte *)extstr; } break;
		}
	}
	return real_getString ? real_getString(name) : 0;
}

EXPORT const GLubyte *glGetStringi(GLenum name, GLuint index) {
	init();
	if (spoof && name == GL_EXTENSIONS && *s_fake_exts) {
		build_exts();
		return index < (GLuint)ext_n ? (const GLubyte *)ext_list[index] : 0;
	}
	return real_getStringi ? real_getStringi(name, index) : 0;
}

EXPORT void glGetIntegerv(GLenum pname, GLint *data) {
	init();
	if (spoof && pname == GL_NUM_EXTENSIONS && data && *s_fake_exts) {
		build_exts();
		*data = ext_n;
		return;
	}
	if (real_getIntegerv) real_getIntegerv(pname, data);
}

/* glReadPixels：先让真驱动读回，再对 RGBA8 结果做每台独立的极微扰动（解 canvas/WebGL 指纹关联）。
 * 只在开关开 + 是 App + 格式是 RGBA/UNSIGNED_BYTE 时动；其它一律原样（深度读回、系统进程、投屏截图都不碰）。*/
EXPORT void glReadPixels(GLint x, GLint y, GLsizei w, GLsizei h, GLenum fmt, GLenum type, void *pixels) {
	init();
	if (real_readPixels) real_readPixels(x, y, w, h, fmt, type, pixels);
	if (pert_on && pixels && w > 0 && h > 0 && fmt == GL_RGBA && type == GL_UNSIGNED_BYTE)
		perturb_rgba((unsigned char *)pixels, x, y, w, h, pert_seed);
}

/* 真机扩展里有、Mali 驱动没有的函数：什么都不做，返回 0 */
static long noop(void) { return 0; }

EXPORT fn_t eglGetProcAddress(const char *name) {
	init();
	if (!name) return 0;
	if (str_eq(name, "glGetString")) return (fn_t)glGetString;
	if (str_eq(name, "glGetStringi")) return (fn_t)glGetStringi;
	if (str_eq(name, "glGetIntegerv")) return (fn_t)glGetIntegerv;
	if (str_eq(name, "glReadPixels")) return (fn_t)glReadPixels;
	fn_t f = real ? (fn_t)dlsym(real, name) : 0;
	if (!f && real_gpa) f = real_gpa(name);
	if (!f && spoof && *s_fake_exts && name[0] == 'g' && name[1] == 'l') f = (fn_t)noop; /* 只在报了真机扩展列表时 */
	return f;
}
