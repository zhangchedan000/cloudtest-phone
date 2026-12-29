// 让「滑动 / 滚动」看起来像真手指，而不是注入命令（踩坑 #228，接 #179 / #181）。
//
// 背景：点击、右键拖拽走的是手机里那块真 uinput 触摸屏（internal/touch，fts_ts，每次压力/接触面积都不同）；
// 唯独滑动一直走安卓自带的 `input swipe`——它合成的 MotionEvent 压力恒为 1.0、来源设备号不是那块触摸屏，
// App 把滑动和点击一比就能看出滑动是「注入」。但滑动又不能改回真 evdev 触摸屏：谷歌桌面会把真触摸屏的注入滑动
// 误判成长按、弹壁纸/小组件菜单（踩坑 #181，魔云腾也因此用框架注入）。
//
// 做法（照 scrcpy / 魔云腾 rfsd 那套 `InputManager.injectInputEvent`）：还是框架注入（不碰 #181 的桌面坑），
// 但把注入的 MotionEvent 做得像真手指——手指类型 FINGER、压力/接触面积每次不同、走人手那种先快后慢带弧度的轨迹，
// 并把事件来源设备号顶成那块真触摸屏 fts_ts，和点击对齐。个别安卓版本注入时可能改写设备号，所以 dev/press 做成
// 命令行参数，方便在真机上对比调参（见下面用法）。
//
// 用法（app_process 跑，shell 身份；管家用 pp-cmdc / docker exec 调）：
//   probe                         列出所有输入设备，并指出 fts_ts 触摸屏的设备号
//   swipe x1 y1 x2 y2 durMs [dev] [press]
//       dev   = ts(默认，用 fts_ts 设备号) | virtual(-1) | <具体数字>
//       press = real(默认，压力/面积抖动) | flat(恒 1.0，模拟老 input swipe 对照)
// 坐标是屏幕像素；和 touch.go 的 Swipe 用同一套人手曲线（首帧迈过安卓触摸门槛，防误判长按）。
import android.content.Context;
import android.content.ContextWrapper;
import android.content.AttributionSource;
import android.content.pm.ApplicationInfo;
import android.hardware.input.InputManager;
import android.os.Looper;
import android.os.Process;
import android.os.SystemClock;
import android.view.InputDevice;
import android.view.InputEvent;
import android.view.MotionEvent;
import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.util.Random;

public class Swipe {
    static final String SHELL_PACKAGE = "com.android.shell";
    static final int INJECT_ASYNC = 0; // INJECT_INPUT_EVENT_MODE_ASYNC
    static Class<?> activityThreadClass;
    static Object activityThread;
    static final Random RND = new Random();

    public static void main(String[] args) throws Exception {
        prepare();
        if (args.length == 0) { System.err.println("用法：probe | swipe x1 y1 x2 y2 durMs [ts|virtual|N] [real|flat]"); return; }
        if ("probe".equals(args[0])) { probe(); return; }
        if ("serve".equals(args[0])) { serve(); return; }
        if ("swipe".equals(args[0])) {
            if (args.length < 6) { System.err.println("swipe 需要 x1 y1 x2 y2 durMs"); return; }
            int x1 = Integer.parseInt(args[1]), y1 = Integer.parseInt(args[2]);
            int x2 = Integer.parseInt(args[3]), y2 = Integer.parseInt(args[4]);
            int dur = Integer.parseInt(args[5]);
            String dev = args.length > 6 ? args[6] : "ts";
            boolean flat = args.length > 7 && "flat".equals(args[7]);
            int deviceId = resolveDevice(dev);
            swipe(x1, y1, x2, y2, dur, deviceId, flat);
            return;
        }
        System.err.println("不认识的命令：" + args[0]);
    }

    // 常驻模式（滚轮跟手，踩坑 #266）：每次新起 app_process 要 1 秒多，滚轮一下一下就慢。
    // 起一次、一直从标准输入读命令，一行一条：swipe x1 y1 x2 y2 durMs [ts|virtual|N] [real|flat]
    // 每条做完回一行 ok / err 原因。标准输入关了（管家断开）就退出。
    static boolean quiet;
    static void serve() throws Exception {
        quiet = true;
        java.io.BufferedReader in = new java.io.BufferedReader(new java.io.InputStreamReader(System.in));
        Integer ts = null;
        System.out.println("ready");
        System.out.flush();
        String line;
        while ((line = in.readLine()) != null) {
            String[] a = line.trim().split("\\s+");
            try {
                if (a.length >= 6 && "swipe".equals(a[0])) {
                    String dev = a.length > 6 ? a[6] : "ts";
                    int deviceId;
                    if ("ts".equals(dev)) { if (ts == null || ts < 0) ts = touchscreenId(); deviceId = ts; }
                    else deviceId = resolveDevice(dev);
                    liveCancel(); // 滚轮插进来：先把没松开的手指收掉
                    swipe(Integer.parseInt(a[1]), Integer.parseInt(a[2]), Integer.parseInt(a[3]), Integer.parseInt(a[4]),
                          Integer.parseInt(a[5]), deviceId, a.length > 7 && "flat".equals(a[7]));
                    System.out.println("ok");
                } else if (a.length >= 2 && "touch".equals(a[0])) {
                    if (ts == null || ts < 0) ts = touchscreenId();
                    live(a, ts);
                    System.out.println("ok");
                } else {
                    System.out.println("err 不认识：" + line);
                }
            } catch (Throwable e) {
                System.out.println("err " + String.valueOf(e).replace('\n', ' '));
            }
            System.out.flush();
        }
        liveCancel(); // 管家断开：绝不把手指留在按下状态
    }

    // 左键实时跟手（踩坑 #284）：鼠标按着拖的时候，手机里的手指一直按着、跟着走。一行一步：
    //   touch b x y              按下
    //   touch m t x y [t x y …]  移动（t = 离按下多少毫秒，按鼠标真实的时间盖，松手后的惯性才对）
    //   touch u [t x y …]        走完剩下的点再抬手
    //   touch c                  取消
    static boolean liveOn;
    static long liveDown, liveLast;
    static double liveX, liveY;
    static double[] liveSt;
    static int liveDev;

    static void live(String[] a, int deviceId) throws Exception {
        String op = a[1];
        if ("b".equals(op)) {
            liveCancel();
            liveDown = liveLast = SystemClock.uptimeMillis();
            liveX = Integer.parseInt(a[2]); liveY = Integer.parseInt(a[3]); liveDev = deviceId;
            liveSt = new double[]{0.2 + RND.nextDouble() * 0.25, 0.05 + RND.nextDouble() * 0.13};
            liveOn = true;
            send(MotionEvent.ACTION_DOWN, liveDown, liveDown, liveX, liveY, liveSt, liveDev);
            return;
        }
        if ("c".equals(op)) { liveCancel(); return; }
        if (!liveOn) throw new IllegalStateException("没有按下的手指");
        for (int i = 2; i + 2 < a.length; i += 3) {
            // 时间只往前走、不超过现在（晚到的点按现在算）
            long t = Math.max(liveLast, Math.min(SystemClock.uptimeMillis(), liveDown + Long.parseLong(a[i])));
            liveX = Integer.parseInt(a[i + 1]); liveY = Integer.parseInt(a[i + 2]); liveLast = t;
            wobble(liveSt);
            send(MotionEvent.ACTION_MOVE, liveDown, t, liveX, liveY, liveSt, liveDev);
        }
        if ("u".equals(op)) {
            liveOn = false;
            send(MotionEvent.ACTION_UP, liveDown, Math.max(liveLast, Math.min(SystemClock.uptimeMillis(), liveLast + 8)), liveX, liveY, liveSt, liveDev);
        }
    }

    static void liveCancel() {
        if (!liveOn) return;
        liveOn = false;
        try { send(MotionEvent.ACTION_CANCEL, liveDown, SystemClock.uptimeMillis(), liveX, liveY, liveSt, liveDev); } catch (Throwable ignored) { }
    }

    static InputManager im() {
        return (InputManager) FakeContext.get().getSystemService(Context.INPUT_SERVICE);
    }

    // 找 fts_ts（或任何触摸屏）的设备号
    static int touchscreenId() {
        InputManager im = im();
        int found = -1;
        for (int id : im.getInputDeviceIds()) {
            InputDevice d = im.getInputDevice(id);
            if (d == null) continue;
            if ((d.getSources() & InputDevice.SOURCE_TOUCHSCREEN) == InputDevice.SOURCE_TOUCHSCREEN) {
                found = id;
                String n = d.getName();
                if (n != null && n.contains("fts")) return id; // 优先我们那块
            }
        }
        return found;
    }

    static int resolveDevice(String dev) {
        if ("virtual".equals(dev)) return -1;        // KeyCharacterMap.VIRTUAL_KEYBOARD / scrcpy 默认
        if ("ts".equals(dev)) return touchscreenId();
        try { return Integer.parseInt(dev); } catch (NumberFormatException e) { return touchscreenId(); }
    }

    static void probe() {
        InputManager im = im();
        for (int id : im.getInputDeviceIds()) {
            InputDevice d = im.getInputDevice(id);
            if (d == null) continue;
            boolean ts = (d.getSources() & InputDevice.SOURCE_TOUCHSCREEN) == InputDevice.SOURCE_TOUCHSCREEN;
            System.out.println("设备号=" + id + " 名称=" + d.getName() + " 源=0x" + Integer.toHexString(d.getSources()) + (ts ? " [触摸屏]" : ""));
        }
        System.out.println("选中的触摸屏设备号 = " + touchscreenId());
    }

    // 和 touch.go 的 Swipe 同款人手曲线：120Hz、首帧迈过触摸门槛（~30px）、先快后慢、略带弧度和抖动。
    static void swipe(int x1, int y1, int x2, int y2, int durMs, int deviceId, boolean flat) throws Exception {
        if (durMs < 60) durMs = 60;
        if (durMs > 5000) durMs = 5000;
        double dx = x2 - x1, dy = y2 - y1;
        double length = Math.hypot(dx, dy);
        double bow = (RND.nextDouble() * 2 - 1) * 0.04 * length;
        double nx = 0, ny = 0;
        if (length > 0) { nx = -dy / length; ny = dx / length; }
        double base = length > 0 ? Math.min(30, length) / length : 0;
        double sx = x1 + RND.nextGaussian(), sy = y1 + RND.nextGaussian();

        long downTime = SystemClock.uptimeMillis();
        // 真手指的力度/面积：压力 0.2~0.45，接触面积 size 0.05~0.18（和 touch.go newFinger 的刻度对应）
        double[] st = flat ? new double[]{1.0, 1.0} : new double[]{0.2 + RND.nextDouble() * 0.25, 0.05 + RND.nextDouble() * 0.13};
        send(MotionEvent.ACTION_DOWN, downTime, downTime, sx, sy, st, deviceId);

        final long frameUs = 8333; // 120Hz
        int n = (int) (durMs * 1000L / frameUs) + 1;
        long start = System.nanoTime();
        for (int i = 1; i <= n; i++) {
            double t = (double) i / n;
            double e = base + (1 - base) * (1 - Math.pow(1 - t, 2.2));
            double arc = Math.sin(Math.PI * t) * bow;
            double x = sx + dx * e + nx * arc + RND.nextGaussian() * 0.5;
            double y = sy + dy * e + ny * arc + RND.nextGaussian() * 0.5;
            if (!flat) wobble(st);
            long now = SystemClock.uptimeMillis();
            send(MotionEvent.ACTION_MOVE, downTime, now, x, y, st, deviceId);
            long targetNs = start + i * frameUs * 1000L;
            long waitNs = targetNs - System.nanoTime();
            if (waitNs > 0) try { Thread.sleep(waitNs / 1_000_000L, (int) (waitNs % 1_000_000L)); } catch (InterruptedException ignored) { }
        }
        send(MotionEvent.ACTION_UP, downTime, SystemClock.uptimeMillis(), x2, y2, st, deviceId);
        if (!quiet) System.out.println("滑动注入完成 设备号=" + deviceId + " 压力=" + (flat ? "1.0(平)" : "真实抖动") + " 帧数=" + n);
    }

    static void wobble(double[] st) {
        st[0] = clamp(st[0] + RND.nextGaussian() * 0.02, 0.08, 0.8);  // 压力
        st[1] = clamp(st[1] + RND.nextGaussian() * 0.01, 0.03, 0.35); // 面积
    }

    static double clamp(double v, double lo, double hi) { return v < lo ? lo : (v > hi ? hi : v); }

    static Method inject;
    static void send(int action, long downTime, long eventTime, double x, double y, double[] st, int deviceId) throws Exception {
        MotionEvent.PointerProperties[] pp = new MotionEvent.PointerProperties[1];
        pp[0] = new MotionEvent.PointerProperties();
        pp[0].id = 0;
        pp[0].toolType = MotionEvent.TOOL_TYPE_FINGER;
        MotionEvent.PointerCoords[] pc = new MotionEvent.PointerCoords[1];
        pc[0] = new MotionEvent.PointerCoords();
        pc[0].x = (float) x;
        pc[0].y = (float) y;
        pc[0].pressure = (float) st[0];
        pc[0].size = (float) st[1];
        pc[0].touchMajor = (float) (st[1] * 255);
        pc[0].touchMinor = (float) (st[1] * 255 * 0.8);
        MotionEvent ev = MotionEvent.obtain(downTime, eventTime, action, 1, pp, pc,
                0, 0, 1f, 1f, deviceId, 0, InputDevice.SOURCE_TOUCHSCREEN, 0);
        if (inject == null) {
            inject = InputManager.class.getMethod("injectInputEvent", InputEvent.class, int.class);
            inject.setAccessible(true);
        }
        inject.invoke(im(), ev, INJECT_ASYNC);
        ev.recycle();
    }

    // ---- 以下照 scrcpy / Audio.java：给 app_process 补一个像 App 的运行环境，好拿到系统 Context ----
    static void prepare() {
        try { Looper.prepareMainLooper(); } catch (Throwable ignored) { }
        try {
            activityThreadClass = Class.forName("android.app.ActivityThread");
            Constructor<?> c = activityThreadClass.getDeclaredConstructor();
            c.setAccessible(true);
            activityThread = c.newInstance();
            set(activityThreadClass, null, "sCurrentActivityThread", activityThread);
            Field sys = activityThreadClass.getDeclaredField("mSystemThread");
            sys.setAccessible(true);
            sys.setBoolean(activityThread, true);
        } catch (Throwable t) { System.err.println("准备 ActivityThread 失败：" + t); }
        try {
            Class<?> cc = Class.forName("android.app.ConfigurationController");
            Class<?> internal = Class.forName("android.app.ActivityThreadInternal");
            Constructor<?> c = cc.getDeclaredConstructor(internal);
            c.setAccessible(true);
            set(activityThreadClass, activityThread, "mConfigurationController", c.newInstance(activityThread));
        } catch (Throwable ignored) { }
        try {
            Class<?> bind = Class.forName("android.app.ActivityThread$AppBindData");
            Constructor<?> c = bind.getDeclaredConstructor();
            c.setAccessible(true);
            Object data = c.newInstance();
            ApplicationInfo info = new ApplicationInfo();
            info.packageName = SHELL_PACKAGE;
            set(bind, data, "appInfo", info);
            set(activityThreadClass, activityThread, "mBoundApplication", data);
        } catch (Throwable t) { System.err.println("填包信息失败：" + t); }
        try {
            android.app.Application app = new android.app.Application();
            set(ContextWrapper.class, app, "mBase", FakeContext.get());
            set(activityThreadClass, activityThread, "mInitialApplication", app);
        } catch (Throwable t) { System.err.println("填 Application 失败：" + t); }
    }

    static void set(Class<?> cls, Object obj, String field, Object value) throws Exception {
        Field f = cls.getDeclaredField(field);
        f.setAccessible(true);
        f.set(obj, value);
    }

    static Context systemContext() {
        try {
            Method m = activityThreadClass.getDeclaredMethod("getSystemContext");
            m.setAccessible(true);
            return (Context) m.invoke(activityThread);
        } catch (Throwable t) { return null; }
    }

    static final class FakeContext extends ContextWrapper {
        private static FakeContext instance;
        static synchronized FakeContext get() {
            if (instance == null) instance = new FakeContext(systemContext());
            return instance;
        }
        private FakeContext(Context base) { super(base); }
        @Override public String getPackageName() { return SHELL_PACKAGE; }
        @Override public String getOpPackageName() { return SHELL_PACKAGE; }
        @Override public AttributionSource getAttributionSource() {
            return new AttributionSource.Builder(Process.myUid()).setPackageName(SHELL_PACKAGE).build();
        }
        @Override public int getDeviceId() { return 0; }
        @Override public Context getApplicationContext() { return this; }
    }
}
