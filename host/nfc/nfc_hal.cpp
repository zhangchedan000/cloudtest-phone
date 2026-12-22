// prism-phone 假 NFC 芯片（NFC HAL stub），踩坑 #219。
//
// 背景：安卓 15/16 的新版 NFC 栈装在 apex（com.android.nfcservices）里。只要机型档案声明了
// android.hardware.nfc 特性（比如仿 Pixel），开机 NfcService 就会起来，然后一直等底层 NFC 芯片——
// 也就是 binder 服务 android.hardware.nfc.INfc/default。等不到就每 ~15 秒 ANR 一次（报错/异常）。
// 魔云腾镜像干脆不含 NFC（声明也不声明），所以不报；我们声明了特性，就必须给一块「芯片」应答。
//
// 这个程序就是那块假芯片：开机注册成 android.hardware.nfc.INfc/default，把 NCI 的开机握手
// （CORE_RESET / CORE_INIT）用固定罐头应答糊弄过去，让 NfcService 顺利初始化、不再卡。手机里
// NFC 开关能开，但不会真读到卡（云手机本来也没真卡）。思路和蓝牙那块自编的 rootcanal 一样：给上层
// 一个有应答的「芯片」。
//
// 实现说明：没有 AOSP 源码树，也不跑 aidl 代码生成器——直接按 INfc V1(AIDL) 的 binder 线格式，
// 用 NDK 的 libbinder_ndk C 接口手写收发。为了产物小、运行时不依赖 libc++，全程只用 C 风格 + pthread，
// 不碰 STL。事务号按 AIDL 规则（FIRST_CALL_TRANSACTION + 方法序号）。
// INfc.aidl 方法顺序：open,close,coreInitialized,factoryReset,getConfig,powerCycle,preDiscover,
// write,setEnableVerboseLogging,isVerboseLoggingEnabled。INfcClientCallback：sendData,sendEvent。
//
// 编译见 host/build-nfc-hal.sh（系统 clang + NDK sysroot 交叉编到 arm64，链真机的 libbinder_ndk）。

#include <android/binder_ibinder.h>
#include <android/binder_ibinder_platform.h>
#include <android/binder_manager.h>
#include <android/binder_process.h>
#include <android/binder_stability.h>
#include <android/binder_status.h>
#include <android/binder_parcel.h>
#include <android/log.h>

#include <pthread.h>
#include <stdint.h>
#include <string.h>

#define LOG_TAG "prism-nfc-hal"
#define ALOGI(...) __android_log_print(ANDROID_LOG_INFO, LOG_TAG, __VA_ARGS__)
#define ALOGE(...) __android_log_print(ANDROID_LOG_ERROR, LOG_TAG, __VA_ARGS__)

static const char* kDescriptor = "android.hardware.nfc.INfc";
static const char* kInstance = "android.hardware.nfc.INfc/default";
static const int32_t kInterfaceVersion = 1;
static const char* kInterfaceHash = "37acf94ceb095ad537b66c3bd77c30a6ad5f5b0e";
// 回调接口描述符。★踩坑 #219：栈传进来的 INfcClientCallback 是个「远端代理 binder」，
// 要对它 AIBinder_transact，必须先给它关联一个「本地定义、描述符一模一样」的 AIBinder_Class
// （AIBinder_associateClass）。不关联，prepareTransaction 直接报 “Class must be defined for a
// remote binder transaction” → 回调发不出去、OPEN_CPLT 到不了栈、enable 失败重试。
static const char* kCbDescriptor = "android.hardware.nfc.INfcClientCallback";

// INfc 事务号（FIRST_CALL_TRANSACTION=1 + 方法序号）
enum {
    TX_open = 1,
    TX_close = 2,
    TX_coreInitialized = 3,
    TX_factoryReset = 4,
    TX_getConfig = 5,
    TX_powerCycle = 6,
    TX_preDiscover = 7,
    TX_write = 8,
    TX_setEnableVerboseLogging = 9,
    TX_isVerboseLoggingEnabled = 10,
    TX_getInterfaceVersion = 16777215,  // FIRST_CALL_TRANSACTION + 16777214
    TX_getInterfaceHash = 16777214,     // FIRST_CALL_TRANSACTION + 16777213
};

// INfcClientCallback 事务号（sendData=1, sendEvent=2）
enum { CB_sendData = 1, CB_sendEvent = 2 };

// NfcEvent（int 背书）
enum {
    EVT_OPEN_CPLT = 0,
    EVT_CLOSE_CPLT = 1,
    EVT_POST_INIT_CPLT = 2,
    EVT_PRE_DISCOVER_CPLT = 3,
    EVT_HCI_NETWORK_RESET = 4,
    EVT_ERROR = 5,
};
enum { ST_OK = 0, ST_FAILED = 1 };  // NfcStatus（int 背书）

// ---------------- 回调（stack 给的 INfcClientCallback），一把锁护着 ----------------
static pthread_mutex_t gCbMu = PTHREAD_MUTEX_INITIALIZER;
static AIBinder* gCb = nullptr;  // 持一份强引用
static AIBinder_Class* gCbClass = nullptr;  // INfcClientCallback 的本地类（main 里定义，用来 associate）

static void setCallback(AIBinder* cb) {
    // ★踩坑 #219：必须先把远端回调 binder 关联到本地 INfcClientCallback 类，否则 transact 发不出去。
    if (cb && gCbClass && !AIBinder_associateClass(cb, gCbClass))
        ALOGE("associateClass(INfcClientCallback) 失败——回调发不出去");
    pthread_mutex_lock(&gCbMu);
    if (gCb) AIBinder_decStrong(gCb);
    gCb = cb;  // 接管 readStrongBinder 的 +1
    pthread_mutex_unlock(&gCbMu);
}
static AIBinder* acquireCallback() {
    pthread_mutex_lock(&gCbMu);
    AIBinder* cb = gCb;
    if (cb) AIBinder_incStrong(cb);
    pthread_mutex_unlock(&gCbMu);
    return cb;
}
// 只清「关的时候那一个」：关完马上又开的话，gCb 已经换成新的回调，不能清掉。
static void clearCallbackIf(AIBinder* cb) {
    pthread_mutex_lock(&gCbMu);
    if (gCb && gCb == cb) {
        AIBinder_decStrong(gCb);
        gCb = nullptr;
    }
    pthread_mutex_unlock(&gCbMu);
}

static volatile int gVerbose = 0;

// ---------------- 任务队列：回调都在 worker 线程上按顺序发，绝不占用 binder 线程 ----------------
// 任务类型：发事件 / 发数据
enum { T_EVENT = 1, T_DATA = 2, T_CLOSE = 3 };
struct Task {
    int kind;
    int32_t a, b;        // 事件：a=event, b=status
    uint8_t data[270];   // 数据：NCI 包（够装任何罐头应答）
    int32_t datalen;
    AIBinder* cb;        // T_CLOSE：关的那一刻的回调（持一份强引用，发完再放）
};
#define QN 64
static Task gQ[QN];
static int gQHead = 0, gQTail = 0;
static pthread_mutex_t gQMu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t gQCv = PTHREAD_COND_INITIALIZER;

static void qPush(const Task& t) {
    pthread_mutex_lock(&gQMu);
    int next = (gQTail + 1) % QN;
    if (next != gQHead) {  // 满了就丢（不该发生）
        gQ[gQTail] = t;
        gQTail = next;
        pthread_cond_signal(&gQCv);
    }
    pthread_mutex_unlock(&gQMu);
}
static void postEvent(int32_t ev, int32_t st) {
    Task t;
    memset(&t, 0, sizeof(t));
    t.kind = T_EVENT;
    t.a = ev;
    t.b = st;
    qPush(t);
}
static void postData(const uint8_t* d, int32_t n) {
    Task t;
    memset(&t, 0, sizeof(t));
    t.kind = T_DATA;
    if (n > (int32_t)sizeof(t.data)) n = sizeof(t.data);
    memcpy(t.data, d, n);
    t.datalen = n;
    qPush(t);
}

// ★oneway：INfcClientCallback.sendData / sendEvent 在 AIDL 里都是 oneway（单向）。必须用
// FLAG_ONEWAY 发，否则按双向发事务语义对不上、发不出去——栈收不到 OPEN_CPLT，enable 卡死到看门狗（踩坑 #219）。
// 往回调发一个事件
static void sendEventTo(AIBinder* cb, int32_t event, int32_t status) {
    AParcel* in = nullptr;
    if (AIBinder_prepareTransaction(cb, &in) == STATUS_OK) {
        AParcel_writeInt32(in, event);
        AParcel_writeInt32(in, status);
        AParcel* out = nullptr;
        AIBinder_transact(cb, CB_sendEvent, &in, &out, FLAG_ONEWAY);
        if (out) AParcel_delete(out);
    }
}
static void cbSendEvent(int32_t event, int32_t status) {
    AIBinder* cb = acquireCallback();
    if (!cb) return;
    sendEventTo(cb, event, status);
    AIBinder_decStrong(cb);
}
// 往回调发一段 NCI 数据（byte[]）
static void cbSendData(const uint8_t* d, int32_t n) {
    AIBinder* cb = acquireCallback();
    if (!cb) return;
    AParcel* in = nullptr;
    if (AIBinder_prepareTransaction(cb, &in) == STATUS_OK) {
        AParcel_writeByteArray(in, (const int8_t*)d, n);
        AParcel* out = nullptr;
        AIBinder_transact(cb, CB_sendData, &in, &out, FLAG_ONEWAY);
        if (out) AParcel_delete(out);
    }
    AIBinder_decStrong(cb);
}

static void* workerMain(void*) {
    for (;;) {
        Task t;
        pthread_mutex_lock(&gQMu);
        while (gQHead == gQTail) pthread_cond_wait(&gQCv, &gQMu);
        t = gQ[gQHead];
        gQHead = (gQHead + 1) % QN;
        pthread_mutex_unlock(&gQMu);
        if (t.kind == T_EVENT)
            cbSendEvent(t.a, t.b);
        else if (t.kind == T_DATA)
            cbSendData(t.data, t.datalen);
        else if (t.kind == T_CLOSE && t.cb) {
            // 先把 CLOSE_CPLT 发出去，再清回调（踩坑 #282）。
            sendEventTo(t.cb, EVT_CLOSE_CPLT, ST_OK);
            clearCallbackIf(t.cb);
            AIBinder_decStrong(t.cb);
        }
    }
    return nullptr;
}

// ---------------- NCI 罐头应答 ----------------
// 收到上层写进来的 NCI 命令，造一个合理的响应/通知发回去（排进队列，worker 发）。
static void handleNci(const uint8_t* cmd, int32_t len) {
    if (len < 3) return;
    uint8_t mt = cmd[0] & 0xE0;   // 消息类型（0x20=命令）
    uint8_t gid = cmd[0] & 0x0F;  // 组
    uint8_t oid = cmd[1] & 0x3F;  // 操作码
    ALOGI("NCI<< mt=%02x gid=%x oid=%x len=%d b=%02x %02x %02x", mt, gid, oid, len,
          cmd[0], cmd[1], cmd[2]);
    if (mt != 0x20) return;       // 只应答命令

    if (gid == 0x00 && oid == 0x00) {  // CORE_RESET
        const uint8_t rsp[] = {0x40, 0x00, 0x01, 0x00};  // CORE_RESET_RSP：状态 OK
        postData(rsp, sizeof(rsp));
        // CORE_RESET_NTF（NCI 2.0）：触发因子/配置状态/NCI版本=0x20/厂商ID/厂商信息长度
        const uint8_t ntf[] = {0x60, 0x00, 0x05, 0x02, 0x01, 0x20, 0x00, 0x00};
        postData(ntf, sizeof(ntf));
        ALOGI("NCI>> CORE_RESET_RSP + NTF(v2.0)");
        return;
    }
    if (gid == 0x00 && oid == 0x01) {  // CORE_INIT
        // CORE_INIT_RSP（★NCI 2.0 字段序，踩坑 #219）。2.0 布局（状态之后）：
        // NFCC特性(4) + 最大逻辑连接(1) + 最大路由表(2) + 最大控制包负载(1) +
        // [HCI网络特性打开时] HCI静态连接数据包大小(1)+信用数(1) + 最大NFC-V帧(2) + RF接口数(1)。
        //
        // ★★ 踩坑 #219 收尾关键：enable 走完 CORE_RESET/CORE_INIT/NFCEE_DISCOVER 全套握手后，
        // 以前仍然卡 ~90 秒到看门狗 SIGABRT。根因在这个响应里：NFC 栈的 nfa_sys 要等 DM/EE/HCI
        // 三个子系统全部「enable 完成」才发 NFA_DM_ENABLE_EVT。DM 在 CORE_INIT 完成、EE 在
        // NFCEE_DISCOVER 回 0 个完成，但 HCI 永远不完成——因为 NCI 2.0 下 HCI 要靠「静态 HCI 连接」
        // 建立回调来推进（nfc_main.cc nfc_enabled → NFC_SetStaticHciCback），而那条连接的
        // 数据包大小/信用数只有在 NFCC 特性里「HCI 网络支持」位（NCI_FEAT_HCI_NETWORK=0x08）置位、
        // 且这里给出非 0 的 buff/credit 时才会被填上。以前特性全 0 → 连接建不起来 → HCI 卡死。
        //
        // 修法：特性首字节置 0x08 打开 HCI 网络；给静态 HCI 连接「数据包大小=255、信用=4」。
        // 这样栈建起静态 HCI 连接、发 open_pipe HCP 命令（走数据包，本 HAL 的 mt!=0x20 直接丢弃、
        // 不应答），几秒后 hcp_response_timeout 到点，HCI 子系统以 TIMEOUT 收尾（等同真机没接安全元件
        // 时 HCI 初始化失败但 NFC 照样开）→ 三子系统齐 → NFA_DM_ENABLE_EVT → enable 成功、不再看门狗。
        const uint8_t rsp[] = {
            0x40, 0x01, 0x13,              // CORE_INIT_RSP, 负载 19 字节
            0x00,                          // status OK
            0x08, 0x00, 0x00, 0x00,        // NFCC Features (4): bit3=NCI_FEAT_HCI_NETWORK
            0x01,                          // Max Logical Connections = 1
            0x00, 0x00,                    // Max Routing Table Size (2, LE) = 0
            0xFF,                          // Max Control Packet Payload Size = 255
            0xFF, 0x04,                    // 静态 HCI 连接：数据包大小=255, 信用=4（都必须非 0）
            0x00, 0x00,                    // Max NFC-V Frame size (2, LE) = 0
            0x00,                          // Num RF interfaces = 0
            0x00, 0x00, 0x00, 0x00, 0x00,  // 尾部补齐到 19 字节
        };
        postData(rsp, sizeof(rsp));
        ALOGI("NCI>> CORE_INIT_RSP(v2.0, HCI_NETWORK=on, maxCtrl=0xFF, ifaces=0)");
        return;
    }
    // 其它命令：回一个同 GID/OID 的响应，状态 OK（让上层命令/响应配对不超时）。
    // CORE_SET_CONFIG_RSP(gid0 oid2) 需要 status + 参数个数(0)，其余给 status 即可。
    if (gid == 0x00 && oid == 0x02) {  // CORE_SET_CONFIG
        const uint8_t rsp[] = {0x40, 0x02, 0x02, 0x00, 0x00};  // status OK + 0 个失败参数
        postData(rsp, sizeof(rsp));
        ALOGI("NCI>> CORE_SET_CONFIG_RSP");
        return;
    }
    // NFCEE_DISCOVER_RSP（gid2 oid0）★踩坑 #219：必须 status + NFCEE 个数。只回 status（通用兜底那样）
    // 的话，栈会把 payload 后面一字节当「NFCEE 个数」读到垃圾值，然后死等那么多个 NFCEE_DISCOVER_NTF，
    // 永远等不到 → enable 卡 90 秒到看门狗。这里明确回 0 个 NFCEE（云手机没安全元件），栈不再等 NTF。
    if (gid == 0x02 && oid == 0x00) {  // NFCEE_DISCOVER
        const uint8_t rsp[] = {0x42, 0x00, 0x02, 0x00, 0x00};  // status OK + NFCEE 个数=0
        postData(rsp, sizeof(rsp));
        ALOGI("NCI>> NFCEE_DISCOVER_RSP(0 个 NFCEE)");
        return;
    }
    uint8_t rsp[4] = {(uint8_t)(0x40 | gid), cmd[1], 0x01, 0x00};
    postData(rsp, sizeof(rsp));
    ALOGI("NCI>> 通用RSP gid=%x oid=%x", gid, oid);
}

// ---------------- parcel 小工具 ----------------
static void writeOkStatus(AParcel* out) {
    AStatus* s = AStatus_newOk();
    AParcel_writeStatusHeader(out, s);
    AStatus_delete(s);
}

// 读 byte[] 的分配器：把数据塞进调用方给的 Buf
struct Buf {
    uint8_t* p;
    int32_t n;
    int32_t cap;
};
static bool byteArrayAllocator(void* arrayData, int32_t length, int8_t** outBuffer) {
    Buf* b = (Buf*)arrayData;
    if (length < 0) {
        *outBuffer = nullptr;
        return true;
    }
    if (length > b->cap) length = b->cap;  // 封顶，防越界
    b->n = length;
    *outBuffer = length == 0 ? nullptr : (int8_t*)b->p;
    return true;
}

// 可空 byte[] 用的 parcelable 带 4 字节长度前缀，封一下
static void writeSizePrefixed(AParcel* out, void (*body)(AParcel*)) {
    int32_t start = AParcel_getDataPosition(out);
    AParcel_writeInt32(out, 0);  // 占位
    body(out);
    int32_t end = AParcel_getDataPosition(out);
    AParcel_setDataPosition(out, start);
    AParcel_writeInt32(out, end - start);
    AParcel_setDataPosition(out, end);
}

static void writeProtocolDiscoveryConfig(AParcel* out) {
    for (int i = 0; i < 9; i++) AParcel_writeByte(out, 0);
}
static void writeNfcConfigBody(AParcel* out) {
    AParcel_writeBool(out, false);  // nfaPollBailOutMode
    AParcel_writeByte(out, 0);      // presenceCheckAlgorithm（byte 背书枚举 DEFAULT=0）
    writeSizePrefixed(out, writeProtocolDiscoveryConfig);  // nfaProprietaryCfg
    AParcel_writeByte(out, 0);      // defaultOffHostRoute
    AParcel_writeByte(out, 0);      // defaultOffHostRouteFelica
    AParcel_writeByte(out, 0);      // defaultSystemCodeRoute
    AParcel_writeByte(out, 0);      // defaultSystemCodePowerState
    AParcel_writeByte(out, 0);      // defaultRoute
    AParcel_writeByte(out, 0);      // offHostESEPipeId
    AParcel_writeByte(out, 0);      // offHostSIMPipeId
    AParcel_writeInt32(out, 261);   // maxIsoDepTransceiveLength（默认 261）
    AParcel_writeByteArray(out, nullptr, 0);  // hostAllowlist（空）
    AParcel_writeByteArray(out, nullptr, 0);  // offHostRouteUicc（空）
    AParcel_writeByteArray(out, nullptr, 0);  // offHostRouteEse（空）
    AParcel_writeByte(out, 0);      // defaultIsoDepRoute
}

// ---------------- binder 服务端分发 ----------------
static binder_status_t onTransact(AIBinder*, transaction_code_t code, const AParcel* in,
                                  AParcel* out) {
    switch (code) {
        case TX_getInterfaceVersion:
            writeOkStatus(out);
            AParcel_writeInt32(out, kInterfaceVersion);
            return STATUS_OK;
        case TX_getInterfaceHash:
            writeOkStatus(out);
            AParcel_writeString(out, kInterfaceHash, (int32_t)strlen(kInterfaceHash));
            return STATUS_OK;
        case TX_open: {
            AIBinder* cb = nullptr;
            AParcel_readStrongBinder(in, &cb);  // +1
            setCallback(cb);
            ALOGI("open()");
            writeOkStatus(out);
            postEvent(EVT_OPEN_CPLT, ST_OK);
            return STATUS_OK;
        }
        case TX_close: {
            int32_t type = 0;
            AParcel_readInt32(in, &type);
            ALOGI("close(%d)", type);
            writeOkStatus(out);
            // ★踩坑 #282：以前在这里排完 CLOSE_CPLT 就立刻清回调，worker 还没来得及发，事件就丢了；
            // 上层等不到「关好了」，安卓 15 上十几秒后看门狗 SIGABRT。改成 worker 发完再清。
            Task t;
            memset(&t, 0, sizeof(t));
            t.kind = T_CLOSE;
            t.cb = acquireCallback();
            qPush(t);
            return STATUS_OK;
        }
        case TX_coreInitialized:
            ALOGI("coreInitialized()");
            writeOkStatus(out);
            postEvent(EVT_POST_INIT_CPLT, ST_OK);
            return STATUS_OK;
        case TX_factoryReset:
            ALOGI("factoryReset()");
            writeOkStatus(out);
            return STATUS_OK;
        case TX_getConfig:
            ALOGI("getConfig()");
            writeOkStatus(out);
            writeSizePrefixed(out, writeNfcConfigBody);
            return STATUS_OK;
        case TX_powerCycle:
            ALOGI("powerCycle()");
            writeOkStatus(out);
            postEvent(EVT_OPEN_CPLT, ST_OK);
            return STATUS_OK;
        case TX_preDiscover:
            ALOGI("preDiscover()");
            writeOkStatus(out);
            postEvent(EVT_PRE_DISCOVER_CPLT, ST_OK);
            return STATUS_OK;
        case TX_write: {
            uint8_t buf[270];
            Buf b = {buf, 0, (int32_t)sizeof(buf)};
            AParcel_readByteArray(in, &b, byteArrayAllocator);
            writeOkStatus(out);
            AParcel_writeInt32(out, b.n);  // 返回写入字节数
            handleNci(b.p, b.n);
            return STATUS_OK;
        }
        case TX_setEnableVerboseLogging: {
            bool e = false;
            AParcel_readBool(in, &e);
            gVerbose = e ? 1 : 0;
            writeOkStatus(out);
            return STATUS_OK;
        }
        case TX_isVerboseLoggingEnabled:
            writeOkStatus(out);
            AParcel_writeBool(out, gVerbose != 0);
            return STATUS_OK;
        default:
            return STATUS_UNKNOWN_TRANSACTION;
    }
}

static void* onCreate(void*) { return nullptr; }
static void onDestroy(void*) {}

// 回调类的 onTransact 永远不会被调用（回调 binder 是远端的，我们只往外发、不接收），给个桩就行。
static binder_status_t cbStubTransact(AIBinder*, transaction_code_t, const AParcel*, AParcel*) {
    return STATUS_UNKNOWN_TRANSACTION;
}

int main() {
    ABinderProcess_setThreadPoolMaxThreadCount(4);

    pthread_t worker;
    pthread_create(&worker, nullptr, workerMain, nullptr);
    pthread_detach(worker);

    // 本地定义 INfcClientCallback 类，供 setCallback 关联远端回调 binder（踩坑 #219）。
    gCbClass = AIBinder_Class_define(kCbDescriptor, onCreate, onDestroy, cbStubTransact);

    AIBinder_Class* clazz = AIBinder_Class_define(kDescriptor, onCreate, onDestroy, onTransact);
    AIBinder* binder = AIBinder_new(clazz, nullptr);
    AIBinder_markVintfStability(binder);

    binder_exception_t ex = AServiceManager_addService(binder, kInstance);
    if (ex != EX_NONE) {
        ALOGE("注册 %s 失败：%d", kInstance, ex);
        return 1;
    }
    ALOGI("假 NFC 芯片已注册：%s（INfc V1）", kInstance);

    ABinderProcess_joinThreadPool();
    return 0;
}
