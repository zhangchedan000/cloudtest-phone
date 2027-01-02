package test.qphone.probe;

// 功能体检探针：装进测试机，从普通 App 的角度把手机的各项功能逐个跑一遍，结果写到
// /data/data/test.qphone.probe/files/probe.json，跑完 logcat 打 "PPPROBE DONE"。
// 只看功能能不能用、数据对不对（能不能拍、能不能录、能不能定位、编解码、存储、网络……），
// 不做「能不能被看出是云手机」那一类检查。编译：bash tools/probe/build.sh

import android.app.*;
import android.app.job.*;
import android.bluetooth.*;
import android.bluetooth.le.*;
import android.content.*;
import android.content.pm.*;
import android.graphics.*;
import android.hardware.*;
import android.hardware.camera2.*;
import android.hardware.display.DisplayManager;
import android.location.*;
import android.media.*;
import android.net.*;
import android.net.wifi.*;
import android.nfc.NfcAdapter;
import android.opengl.*;
import android.os.*;
import android.provider.*;
import android.security.keystore.*;
import android.service.notification.StatusBarNotification;
import android.speech.SpeechRecognizer;
import android.speech.tts.TextToSpeech;
import android.telephony.TelephonyManager;
import android.util.*;
import android.view.*;
import android.view.inputmethod.*;
import android.webkit.*;
import org.json.*;
import java.io.*;
import java.net.*;
import java.nio.*;
import java.security.*;
import java.security.spec.ECGenParameterSpec;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.*;
import javax.crypto.*;
import javax.crypto.spec.GCMParameterSpec;
import javax.net.ssl.HttpsURLConnection;

public class Probe extends Activity {
    interface Check { JSONObject run() throws Exception; }
    static final String TAG = "PPPROBE";
    static final CountDownLatch JOB = new CountDownLatch(1);
    final JSONObject all = new JSONObject();
    final ExecutorService pool = Executors.newCachedThreadPool();
    Handler ui;
    HandlerThread bg;
    Handler bgh;

    static final CountDownLatch FGS = new CountDownLatch(1);
    public static class Fgs extends Service {
        public IBinder onBind(Intent i) { return null; }
        public int onStartCommand(Intent i, int f, int id) {
            NotificationManager nm = getSystemService(NotificationManager.class);
            nm.createNotificationChannel(new NotificationChannel("ppfgs", "probe fgs", NotificationManager.IMPORTANCE_LOW));
            Notification n = new Notification.Builder(this, "ppfgs").setSmallIcon(android.R.drawable.ic_dialog_info).setContentTitle("probe").build();
            try { startForeground(43, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC); FGS.countDown(); } catch (Throwable e) { Log.e(TAG, "fgs " + e); }
            return START_NOT_STICKY;
        }
    }

    public static class Job extends JobService {
        public boolean onStartJob(JobParameters p) { JOB.countDown(); return false; }
        public boolean onStopJob(JobParameters p) { return false; }
    }

    static JSONObject o() { return new JSONObject(); }
    static JSONObject ok(boolean good) throws JSONException { return o().put("ok", good ? "ok" : "fail"); }
    static JSONObject warn() throws JSONException { return o().put("ok", "warn"); }

    @Override public void onCreate(Bundle b) {
        super.onCreate(b);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        ui = new Handler(Looper.getMainLooper());
        bg = new HandlerThread("probe"); bg.start(); bgh = new Handler(bg.getLooper());
        final TextView_ tv = new TextView_(this);
        setContentView(tv.view);
        new Thread(() -> { runAll(); ui.post(() -> tv.set("done")); }).start();
    }

    // 不引 R 资源，直接用系统 TextView
    static class TextView_ {
        final android.widget.TextView view;
        TextView_(Context c) { view = new android.widget.TextView(c); view.setText("probe running"); view.setTextSize(24); }
        void set(String s) { view.setText(s); }
    }

    void run(String name, long timeoutMs, Check c) {
        long t0 = SystemClock.elapsedRealtime();
        JSONObject r;
        Future<JSONObject> f = pool.submit(c::run);
        try {
            r = f.get(timeoutMs, TimeUnit.MILLISECONDS);
        } catch (TimeoutException e) {
            f.cancel(true);
            r = o(); try { r.put("ok", "fail").put("error", "超时 " + timeoutMs + "ms"); } catch (JSONException ignored) { }
        } catch (Throwable e) {
            Throwable x = e instanceof ExecutionException && e.getCause() != null ? e.getCause() : e;
            r = o(); try { r.put("ok", "fail").put("error", x.getClass().getSimpleName() + ": " + x.getMessage()); } catch (JSONException ignored) { }
        }
        try { r.put("ms", SystemClock.elapsedRealtime() - t0); all.put(name, r); } catch (JSONException ignored) { }
        Log.i(TAG, "CHECK " + name + " " + r.optString("ok"));
        save();
    }

    synchronized void save() {
        try (FileOutputStream f = openFileOutput("probe.json", MODE_PRIVATE)) { f.write(all.toString(1).getBytes("UTF-8")); }
        catch (Exception ignored) { }
    }

    void runAll() {
        run("system", 5000, this::system);
        run("time", 15000, this::time);
        run("network", 60000, this::network);
        run("display", 8000, this::display);
        run("ui_fps", 8000, this::uiFps);
        run("gles", 15000, this::gles);
        run("sensors", 15000, this::sensors);
        run("camera", 60000, this::camera);
        run("audio_play", 10000, this::audioPlay);
        run("audio_record", 10000, this::audioRecord);
        run("codecs", 60000, this::codecs);
        run("location", 40000, this::location);
        run("storage", 60000, this::storage);
        run("mediastore", 10000, this::mediaStore);
        run("keystore", 30000, this::keystore);
        run("notification", 8000, this::notification);
        run("jobscheduler", 25000, this::job);
        run("alarm", 25000, this::alarm);
        run("vibrator", 5000, this::vibrator);
        run("nfc", 5000, this::nfc);
        run("bluetooth", 15000, this::bluetooth);
        run("wifi", 10000, this::wifi);
        run("telephony", 5000, this::telephony);
        run("battery", 5000, this::battery);
        run("clipboard", 5000, this::clipboard);
        run("ime", 5000, this::ime);
        run("webview", 30000, this::webview);
        run("intents", 8000, this::intents);
        run("providers", 10000, this::providers);
        run("packages_features", 8000, this::packages);
        run("tts", 25000, this::tts);
        run("download", 40000, this::download);
        run("cpu_memory", 20000, this::cpuMem);
        run("fonts", 5000, this::fonts);
        run("biometric_lock", 5000, this::biometric);
        run("video_record", 40000, this::videoRecord);
        run("udp", 15000, this::udp);
        run("foreground_service", 15000, this::fgs);
        run("exact_alarm", 20000, this::exactAlarm);
        run("contacts", 15000, this::contacts);
        run("accounts_google", 8000, this::accountsGoogle);
        run("audio_routing", 10000, this::audioRouting);
        run("power", 8000, this::power);
        run("region", 15000, this::region);
        try { all.put("_done", true); } catch (JSONException ignored) { }
        save();
        Log.i(TAG, "DONE");
    }

    // ---------- 系统 ----------
    JSONObject system() throws Exception {
        JSONObject r = ok(true);
        r.put("sdk", Build.VERSION.SDK_INT).put("release", Build.VERSION.RELEASE).put("patch", Build.VERSION.SECURITY_PATCH)
         .put("model", Build.MODEL).put("brand", Build.BRAND).put("abis", new JSONArray(Build.SUPPORTED_ABIS))
         .put("locale", Locale.getDefault().toLanguageTag()).put("tz", TimeZone.getDefault().getID())
         .put("uptimeS", SystemClock.elapsedRealtime() / 1000)
         .put("autoTime", Settings.Global.getInt(getContentResolver(), Settings.Global.AUTO_TIME, -1))
         .put("autoTz", Settings.Global.getInt(getContentResolver(), Settings.Global.AUTO_TIME_ZONE, -1))
         .put("devOptions", Settings.Global.getInt(getContentResolver(), Settings.Global.DEVELOPMENT_SETTINGS_ENABLED, 0))
         .put("airplane", Settings.Global.getInt(getContentResolver(), Settings.Global.AIRPLANE_MODE_ON, 0));
        if (r.getInt("airplane") == 1) r.put("ok", "warn");
        return r;
    }

    // ---------- 时间：和网络时间差多少 ----------
    JSONObject time() throws Exception {
        JSONObject r = o();
        HttpsURLConnection c = (HttpsURLConnection) new URL("https://www.google.com/generate_204").openConnection();
        c.setConnectTimeout(8000); c.setReadTimeout(8000);
        long a = System.currentTimeMillis(); c.getResponseCode(); long b2 = System.currentTimeMillis();
        long server = c.getHeaderFieldDate("Date", 0); c.disconnect();
        long off = (a + b2) / 2 - server; // Date 只精确到秒
        r.put("offsetMs", off).put("tzOffsetMin", TimeZone.getDefault().getOffset(a) / 60000);
        r.put("ok", Math.abs(off) < 3000 ? "ok" : Math.abs(off) < 30000 ? "warn" : "fail");
        return r;
    }

    // ---------- 网络 ----------
    JSONObject network() throws Exception {
        JSONObject r = o();
        ConnectivityManager cm = getSystemService(ConnectivityManager.class);
        Network n = cm.getActiveNetwork();
        NetworkCapabilities caps = n == null ? null : cm.getNetworkCapabilities(n);
        LinkProperties lp = n == null ? null : cm.getLinkProperties(n);
        r.put("active", n != null);
        if (caps != null) {
            r.put("validated", caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED))
             .put("internet", caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET))
             .put("notMetered", caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED))
             .put("wifi", caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)).put("cell", caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR))
             .put("vpn", caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN))
             .put("downKbps", caps.getLinkDownstreamBandwidthKbps());
        }
        if (lp != null) {
            JSONArray dns = new JSONArray(); for (InetAddress d : lp.getDnsServers()) dns.put(d.getHostAddress());
            boolean v6 = false; for (LinkAddress la : lp.getLinkAddresses()) if (la.getAddress() instanceof Inet6Address && !la.getAddress().isLinkLocalAddress()) v6 = true;
            r.put("dns", dns).put("privateDns", lp.isPrivateDnsActive()).put("ipv6Addr", v6).put("mtu", lp.getMtu());
        }
        JSONObject res = o(); int dnsOk = 0;
        for (String h : new String[]{"www.google.com", "play.googleapis.com", "www.youtube.com", "www.baidu.com", "www.cloudflare.com"}) {
            long t = SystemClock.elapsedRealtime();
            try { InetAddress.getAllByName(h); res.put(h, SystemClock.elapsedRealtime() - t); dnsOk++; } catch (Exception e) { res.put(h, "失败"); }
        }
        r.put("dnsMs", res);
        JSONObject https = o(); int httpOk = 0;
        for (String u : new String[]{"https://www.google.com/generate_204", "https://connectivitycheck.gstatic.com/generate_204",
                "https://play.googleapis.com/generate_204", "https://www.youtube.com/", "https://www.wikipedia.org/", "https://www.cloudflare.com/cdn-cgi/trace"}) {
            long t = SystemClock.elapsedRealtime();
            try {
                HttpURLConnection c = (HttpURLConnection) new URL(u).openConnection(); c.setConnectTimeout(8000); c.setReadTimeout(8000);
                int code = c.getResponseCode(); InputStream in = code < 400 ? c.getInputStream() : c.getErrorStream();
                if (in != null) { byte[] buf = new byte[8192]; while (in.read(buf) > 0) { } in.close(); }
                https.put(u, code + " " + (SystemClock.elapsedRealtime() - t) + "ms"); if (code < 400) httpOk++;
            } catch (Exception e) { https.put(u, "失败 " + e.getClass().getSimpleName()); }
        }
        r.put("https", https);
        // IPv6 能不能真出去（只看通不通）
        try { Socket s = new Socket(); s.connect(new InetSocketAddress(InetAddress.getByName("2001:4860:4860::8888"), 443), 4000); s.close(); r.put("ipv6Out", true); }
        catch (Exception e) { r.put("ipv6Out", false); }
        // 下载速度
        try {
            HttpURLConnection c = (HttpURLConnection) new URL("https://speed.cloudflare.com/__down?bytes=10000000").openConnection();
            c.setConnectTimeout(8000); c.setReadTimeout(15000);
            long t = SystemClock.elapsedRealtime(); long total = 0; InputStream in = c.getInputStream(); byte[] buf = new byte[65536]; int k;
            while ((k = in.read(buf)) > 0) total += k; in.close();
            long ms = Math.max(1, SystemClock.elapsedRealtime() - t);
            r.put("downloadMbps", Math.round(total * 8.0 / ms / 100) / 10.0);
        } catch (Exception e) { r.put("downloadMbps", "失败 " + e.getClass().getSimpleName()); }
        boolean good = n != null && caps != null && caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) && dnsOk >= 4 && httpOk >= 5;
        r.put("ok", good ? "ok" : (httpOk >= 3 ? "warn" : "fail"));
        return r;
    }

    // ---------- 屏幕 ----------
    JSONObject display() throws Exception {
        JSONObject r = ok(true);
        DisplayManager dm = getSystemService(DisplayManager.class);
        JSONArray ds = new JSONArray();
        for (Display d : dm.getDisplays()) {
            DisplayMetrics m = new DisplayMetrics(); d.getRealMetrics(m);
            JSONArray modes = new JSONArray(); for (Display.Mode md : d.getSupportedModes()) modes.put(md.getPhysicalWidth() + "x" + md.getPhysicalHeight() + "@" + Math.round(md.getRefreshRate()));
            Display.HdrCapabilities hc = d.getHdrCapabilities();
            ds.put(o().put("id", d.getDisplayId()).put("size", m.widthPixels + "x" + m.heightPixels).put("dpi", m.densityDpi)
                    .put("refresh", d.getRefreshRate()).put("modes", modes).put("rotation", d.getRotation()).put("state", d.getState())
                    .put("hdr", hc == null ? 0 : hc.getSupportedHdrTypes().length).put("wideColor", d.isWideColorGamut()));
            if (m.widthPixels <= 0 || d.getState() != Display.STATE_ON) r.put("ok", "fail");
            boolean hit = false; for (Display.Mode md : d.getSupportedModes()) if (Math.abs(md.getRefreshRate() - d.getRefreshRate()) < 1) hit = true;
            if (!hit && !"fail".equals(r.optString("ok"))) r.put("ok", "warn").put("refreshNotInModes", true);
        }
        r.put("displays", ds).put("brightness", Settings.System.getInt(getContentResolver(), Settings.System.SCREEN_BRIGHTNESS, -1))
         .put("fontScale", getResources().getConfiguration().fontScale);
        return r;
    }

    // 界面实际帧率：连着 2 秒要帧
    JSONObject uiFps() throws Exception {
        final AtomicInteger frames = new AtomicInteger(); final AtomicLong first = new AtomicLong(), last = new AtomicLong();
        final CountDownLatch done = new CountDownLatch(1); final AtomicLong worst = new AtomicLong();
        ui.post(() -> Choreographer.getInstance().postFrameCallback(new Choreographer.FrameCallback() {
            public void doFrame(long t) {
                if (first.get() == 0) first.set(t);
                else worst.set(Math.max(worst.get(), t - last.get()));
                last.set(t); frames.incrementAndGet();
                getWindow().getDecorView().invalidate();
                if (t - first.get() < 2_000_000_000L) Choreographer.getInstance().postFrameCallback(this); else done.countDown();
            }
        }));
        done.await(6, TimeUnit.SECONDS);
        double secs = Math.max(1, last.get() - first.get()) / 1e9;
        double fps = (frames.get() - 1) / secs;
        return o().put("fps", Math.round(fps * 10) / 10.0).put("worstFrameMs", worst.get() / 1_000_000).put("ok", fps >= 50 ? "ok" : fps >= 30 ? "warn" : "fail");
    }

    // ---------- 显卡：真画一帧再读回来看颜色对不对 ----------
    JSONObject gles() throws Exception {
        JSONObject r = o();
        EGLDisplay d = EGL14.eglGetDisplay(EGL14.EGL_DEFAULT_DISPLAY);
        int[] v = new int[2]; if (!EGL14.eglInitialize(d, v, 0, v, 1)) throw new IllegalStateException("eglInitialize");
        int[] attr = {EGL14.EGL_RENDERABLE_TYPE, 0x40 /*ES3*/, EGL14.EGL_SURFACE_TYPE, EGL14.EGL_PBUFFER_BIT,
                EGL14.EGL_RED_SIZE, 8, EGL14.EGL_GREEN_SIZE, 8, EGL14.EGL_BLUE_SIZE, 8, EGL14.EGL_ALPHA_SIZE, 8, EGL14.EGL_NONE};
        EGLConfig[] cf = new EGLConfig[1]; int[] n = new int[1];
        EGL14.eglChooseConfig(d, attr, 0, cf, 0, 1, n, 0); if (n[0] == 0) throw new IllegalStateException("没有 ES3 配置");
        EGLContext ctx = EGL14.eglCreateContext(d, cf[0], EGL14.EGL_NO_CONTEXT, new int[]{EGL14.EGL_CONTEXT_CLIENT_VERSION, 3, EGL14.EGL_NONE}, 0);
        EGLSurface s = EGL14.eglCreatePbufferSurface(d, cf[0], new int[]{EGL14.EGL_WIDTH, 256, EGL14.EGL_HEIGHT, 256, EGL14.EGL_NONE}, 0);
        EGL14.eglMakeCurrent(d, s, s, ctx);
        r.put("egl", v[0] + "." + v[1]).put("renderer", GLES20.glGetString(GLES20.GL_RENDERER)).put("version", GLES20.glGetString(GLES20.GL_VERSION))
         .put("glsl", GLES20.glGetString(GLES20.GL_SHADING_LANGUAGE_VERSION));
        String ext = GLES20.glGetString(GLES20.GL_EXTENSIONS); r.put("extensions", ext == null ? 0 : ext.split(" ").length);
        int[] mt = new int[1]; GLES20.glGetIntegerv(GLES20.GL_MAX_TEXTURE_SIZE, mt, 0); r.put("maxTexture", mt[0]);
        // 着色器画一个三角形
        String vs = "#version 300 es\nin vec2 p;void main(){gl_Position=vec4(p,0.,1.);}";
        String fs = "#version 300 es\nprecision mediump float;out vec4 c;void main(){c=vec4(0.,1.,0.,1.);}";
        int prog = GLES30.glCreateProgram();
        for (int i = 0; i < 2; i++) {
            int sh = GLES30.glCreateShader(i == 0 ? GLES30.GL_VERTEX_SHADER : GLES30.GL_FRAGMENT_SHADER);
            GLES30.glShaderSource(sh, i == 0 ? vs : fs); GLES30.glCompileShader(sh);
            int[] st = new int[1]; GLES30.glGetShaderiv(sh, GLES30.GL_COMPILE_STATUS, st, 0); if (st[0] == 0) throw new IllegalStateException("着色器编译失败");
            GLES30.glAttachShader(prog, sh);
        }
        GLES30.glBindAttribLocation(prog, 0, "p"); GLES30.glLinkProgram(prog); GLES30.glUseProgram(prog);
        FloatBuffer fb = ByteBuffer.allocateDirect(24).order(ByteOrder.nativeOrder()).asFloatBuffer(); fb.put(new float[]{-1, -1, 1, -1, -1, 1}).position(0);
        GLES30.glViewport(0, 0, 256, 256);
        GLES30.glClearColor(1, 0, 0, 1); GLES30.glClear(GLES30.GL_COLOR_BUFFER_BIT);
        GLES30.glEnableVertexAttribArray(0); GLES30.glVertexAttribPointer(0, 2, GLES30.GL_FLOAT, false, 0, fb);
        long t = System.nanoTime();
        for (int i = 0; i < 200; i++) GLES30.glDrawArrays(GLES30.GL_TRIANGLES, 0, 3);
        ByteBuffer px = ByteBuffer.allocateDirect(256 * 256 * 4);
        GLES30.glReadPixels(0, 0, 256, 256, GLES30.GL_RGBA, GLES30.GL_UNSIGNED_BYTE, px);
        r.put("draw200Ms", (System.nanoTime() - t) / 1_000_000);
        int green = px.get((10 * 256 + 10) * 4 + 1) & 255, red = px.get((245 * 256 + 245) * 4) & 255;
        int err = GLES30.glGetError();
        r.put("triangleGreen", green).put("backgroundRed", red).put("glError", err);
        EGL14.eglMakeCurrent(d, EGL14.EGL_NO_SURFACE, EGL14.EGL_NO_SURFACE, EGL14.EGL_NO_CONTEXT);
        EGL14.eglDestroySurface(d, s); EGL14.eglDestroyContext(d, ctx); EGL14.eglTerminate(d);
        PackageManager pm = getPackageManager();
        FeatureInfo[] fi = pm.getSystemAvailableFeatures(); String vk = "无";
        for (FeatureInfo f : fi) if ("android.hardware.vulkan.version".equals(f.name)) vk = Integer.toHexString(f.version);
        r.put("vulkan", vk).put("glesFeature", Integer.toHexString(((ActivityManager) getSystemService(ACTIVITY_SERVICE)).getDeviceConfigurationInfo().reqGlEsVersion));
        r.put("ok", green > 200 && red > 200 && err == 0 ? "ok" : "fail");
        return r;
    }

    // ---------- 传感器：每种真收 1.5 秒数据 ----------
    JSONObject sensors() throws Exception {
        final SensorManager sm = getSystemService(SensorManager.class);
        JSONObject r = o(); JSONArray list = new JSONArray();
        for (Sensor s : sm.getSensorList(Sensor.TYPE_ALL)) list.put(s.getType() + ":" + s.getName());
        r.put("list", list).put("count", list.length());
        int[] types = {Sensor.TYPE_ACCELEROMETER, Sensor.TYPE_GYROSCOPE, Sensor.TYPE_MAGNETIC_FIELD, Sensor.TYPE_LIGHT, Sensor.TYPE_PROXIMITY,
                Sensor.TYPE_PRESSURE, Sensor.TYPE_GRAVITY, Sensor.TYPE_LINEAR_ACCELERATION, Sensor.TYPE_ROTATION_VECTOR, Sensor.TYPE_GAME_ROTATION_VECTOR,
                Sensor.TYPE_STEP_COUNTER, Sensor.TYPE_STEP_DETECTOR, Sensor.TYPE_ACCELEROMETER_UNCALIBRATED, Sensor.TYPE_GYROSCOPE_UNCALIBRATED,
                Sensor.TYPE_MAGNETIC_FIELD_UNCALIBRATED, Sensor.TYPE_SIGNIFICANT_MOTION, Sensor.TYPE_AMBIENT_TEMPERATURE, Sensor.TYPE_RELATIVE_HUMIDITY};
        final Map<Integer, int[]> count = new ConcurrentHashMap<>();
        final Map<Integer, float[]> lastV = new ConcurrentHashMap<>();
        final Map<Integer, Boolean> finite = new ConcurrentHashMap<>();
        final Map<Integer, long[]> ts = new ConcurrentHashMap<>();
        SensorEventListener l = new SensorEventListener() {
            public void onSensorChanged(SensorEvent e) {
                int t = e.sensor.getType();
                count.computeIfAbsent(t, k -> new int[1])[0]++;
                lastV.put(t, e.values.clone());
                for (float f : e.values) if (!Float.isFinite(f)) finite.put(t, false);
                long[] x = ts.computeIfAbsent(t, k -> new long[]{e.timestamp, e.timestamp}); x[1] = e.timestamp;
            }
            public void onAccuracyChanged(Sensor s, int a) { }
        };
        JSONObject per = o(); int coreOk = 0; int coreHave = 0;
        for (int t : types) { Sensor s = sm.getDefaultSensor(t); if (s != null && t != Sensor.TYPE_SIGNIFICANT_MOTION) sm.registerListener(l, s, 20000, bgh); }
        Thread.sleep(1600);
        sm.unregisterListener(l);
        for (int t : types) {
            Sensor s = sm.getDefaultSensor(t);
            if (s == null) { per.put(String.valueOf(t), "没有"); continue; }
            int c = count.containsKey(t) ? count.get(t)[0] : 0;
            JSONObject x = o().put("name", s.getName()).put("events", c).put("finite", !Boolean.FALSE.equals(finite.get(t)));
            if (c > 1) { long[] tt = ts.get(t); x.put("hz", Math.round((c - 1) * 1e9 / Math.max(1, tt[1] - tt[0]))); }
            float[] lv = lastV.get(t); if (lv != null) { JSONArray a = new JSONArray(); for (int i = 0; i < Math.min(3, lv.length); i++) a.put(Math.round(lv[i] * 100) / 100.0); x.put("last", a); }
            if (t == Sensor.TYPE_ACCELEROMETER && lv != null) x.put("gMagnitude", Math.round(Math.sqrt(lv[0] * lv[0] + lv[1] * lv[1] + lv[2] * lv[2]) * 100) / 100.0);
            per.put(String.valueOf(t), x);
            if (t == Sensor.TYPE_ACCELEROMETER || t == Sensor.TYPE_GYROSCOPE || t == Sensor.TYPE_MAGNETIC_FIELD) { coreHave++; if (c >= 10 && x.getBoolean("finite")) coreOk++; }
        }
        r.put("per", per);
        double g = per.optJSONObject("1") != null ? per.getJSONObject("1").optDouble("gMagnitude", 0) : 0;
        r.put("ok", coreHave == 3 && coreOk == 3 && g > 9.0 && g < 10.6 ? "ok" : coreOk > 0 ? "warn" : "fail");
        return r;
    }

    // ---------- 相机：每个摄像头都真开、出预览帧、拍一张 ----------
    JSONObject camera() throws Exception {
        CameraManager cm = getSystemService(CameraManager.class);
        JSONObject r = o(); JSONArray cams = new JSONArray(); int good = 0;
        String[] ids = cm.getCameraIdList();
        for (String id : ids) {
            JSONObject c = o().put("id", id);
            try {
                CameraCharacteristics ch = cm.getCameraCharacteristics(id);
                Integer facing = ch.get(CameraCharacteristics.LENS_FACING);
                c.put("facing", facing == null ? "?" : facing == 0 ? "front" : facing == 1 ? "back" : "external")
                 .put("level", ch.get(CameraCharacteristics.INFO_SUPPORTED_HARDWARE_LEVEL))
                 .put("flash", ch.get(CameraCharacteristics.FLASH_INFO_AVAILABLE));
                android.hardware.camera2.params.StreamConfigurationMap map = ch.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP);
                Size big = null; for (Size s : map.getOutputSizes(ImageFormat.JPEG)) if (big == null || (long) s.getWidth() * s.getHeight() > (long) big.getWidth() * big.getHeight()) big = s;
                c.put("maxJpeg", big == null ? "无" : big.toString());
                camOnce(cm, id, big, c);
                if (c.optInt("previewFrames") >= 10 && c.optInt("jpegBytes") > 10000) good++;
            } catch (Throwable e) { c.put("error", e.getClass().getSimpleName() + ": " + e.getMessage()); }
            cams.put(c);
        }
        r.put("count", ids.length).put("cams", cams);
        r.put("ok", ids.length > 0 && good == ids.length ? "ok" : good > 0 ? "warn" : "fail");
        return r;
    }

    void camOnce(CameraManager cm, String id, Size big, final JSONObject c) throws Exception {
        final BlockingQueue<Object> q = new LinkedBlockingQueue<>();
        final ImageReader prev = ImageReader.newInstance(640, 480, ImageFormat.YUV_420_888, 4);
        final Size js = big == null ? new Size(1280, 720) : big;
        final ImageReader jpg = ImageReader.newInstance(js.getWidth(), js.getHeight(), ImageFormat.JPEG, 2);
        final AtomicInteger frames = new AtomicInteger(); final AtomicReference<String> luma = new AtomicReference<>("");
        prev.setOnImageAvailableListener(rd -> {
            Image im = rd.acquireLatestImage(); if (im == null) return;
            if (frames.incrementAndGet() % 10 == 0) { // 看画面是不是全黑 / 一片死色
                ByteBuffer y = im.getPlanes()[0].getBuffer(); int rs = im.getPlanes()[0].getRowStride();
                long sum = 0, sq = 0, n = 0; for (int row = 0; row < 480; row += 8) for (int col = 0; col < 640; col += 8) { int v = y.get(row * rs + col) & 255; sum += v; sq += (long) v * v; n++; }
                double mean = sum / (double) n; luma.set(Math.round(mean) + "±" + Math.round(Math.sqrt(Math.max(0, sq / (double) n - mean * mean))));
            }
            im.close();
        }, bgh);
        jpg.setOnImageAvailableListener(rd -> { Image im = rd.acquireNextImage(); q.add(im.getPlanes()[0].getBuffer().remaining()); im.close(); }, bgh);
        cm.openCamera(id, new CameraDevice.StateCallback() {
            public void onOpened(CameraDevice d) { q.add(d); }
            public void onDisconnected(CameraDevice d) { q.add("disconnected"); d.close(); }
            public void onError(CameraDevice d, int e) { q.add("error " + e); d.close(); }
        }, bgh);
        Object got = q.poll(8, TimeUnit.SECONDS);
        if (!(got instanceof CameraDevice)) throw new IllegalStateException("打不开：" + got);
        final CameraDevice dev = (CameraDevice) got;
        try {
            long t0 = SystemClock.elapsedRealtime();
            dev.createCaptureSession(Arrays.asList(prev.getSurface(), jpg.getSurface()), new CameraCaptureSession.StateCallback() {
                public void onConfigured(CameraCaptureSession s) { q.add(s); }
                public void onConfigureFailed(CameraCaptureSession s) { q.add("配置失败"); }
            }, bgh);
            got = q.poll(8, TimeUnit.SECONDS);
            if (!(got instanceof CameraCaptureSession)) throw new IllegalStateException("会话：" + got);
            CameraCaptureSession ses = (CameraCaptureSession) got;
            CaptureRequest.Builder rb = dev.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW); rb.addTarget(prev.getSurface());
            ses.setRepeatingRequest(rb.build(), null, bgh);
            Thread.sleep(2000);
            int f = frames.get(); c.put("previewFrames", f).put("previewFps", Math.round(f / ((SystemClock.elapsedRealtime() - t0) / 1000.0))).put("luma", luma.get());
            CaptureRequest.Builder sb = dev.createCaptureRequest(CameraDevice.TEMPLATE_STILL_CAPTURE); sb.addTarget(jpg.getSurface());
            long t1 = SystemClock.elapsedRealtime();
            ses.capture(sb.build(), null, bgh);
            Object b = q.poll(8, TimeUnit.SECONDS);
            c.put("jpegBytes", b instanceof Integer ? (Integer) b : 0).put("jpegMs", SystemClock.elapsedRealtime() - t1);
            ses.close();
        } finally { dev.close(); prev.close(); jpg.close(); }
    }

    // ---------- 声音：播 1 秒，看播放进度有没有走 ----------
    JSONObject audioPlay() throws Exception {
        AudioManager am = getSystemService(AudioManager.class);
        JSONObject r = o(); JSONArray outs = new JSONArray();
        for (AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)) outs.put(d.getType() + ":" + d.getProductName());
        r.put("outputs", outs).put("musicVol", am.getStreamVolume(AudioManager.STREAM_MUSIC) + "/" + am.getStreamMaxVolume(AudioManager.STREAM_MUSIC))
         .put("ringer", am.getRingerMode()).put("sampleRate", am.getProperty(AudioManager.PROPERTY_OUTPUT_SAMPLE_RATE))
         .put("framesPerBuffer", am.getProperty(AudioManager.PROPERTY_OUTPUT_FRAMES_PER_BUFFER));
        int rate = 48000; int min = AudioTrack.getMinBufferSize(rate, AudioFormat.CHANNEL_OUT_STEREO, AudioFormat.ENCODING_PCM_16BIT);
        AudioTrack t = new AudioTrack.Builder().setAudioAttributes(new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA).build())
                .setAudioFormat(new AudioFormat.Builder().setSampleRate(rate).setChannelMask(AudioFormat.CHANNEL_OUT_STEREO).setEncoding(AudioFormat.ENCODING_PCM_16BIT).build())
                .setBufferSizeInBytes(Math.max(min, 19200)).setTransferMode(AudioTrack.MODE_STREAM).build();
        short[] buf = new short[rate * 2]; for (int i = 0; i < rate; i++) { short v = (short) (Math.sin(i * 2 * Math.PI * 440 / rate) * 3000); buf[2 * i] = v; buf[2 * i + 1] = v; }
        t.play(); long t0 = SystemClock.elapsedRealtime();
        int w = t.write(buf, 0, buf.length);
        Thread.sleep(300);
        int head = t.getPlaybackHeadPosition(); long el = SystemClock.elapsedRealtime() - t0;
        AudioTimestamp ts = new AudioTimestamp(); boolean hasTs = t.getTimestamp(ts);
        t.stop(); t.release();
        r.put("written", w).put("headFrames", head).put("elapsedMs", el).put("timestamp", hasTs).put("underruns", -1);
        double expect = el * rate / 1000.0;
        r.put("ok", w == buf.length && head > expect * 0.6 ? "ok" : head > 0 ? "warn" : "fail");
        return r;
    }

    // ---------- 录音：录 1.5 秒，看有没有数据 ----------
    JSONObject audioRecord() throws Exception {
        AudioManager am = getSystemService(AudioManager.class);
        JSONObject r = o(); JSONArray ins = new JSONArray();
        for (AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_INPUTS)) ins.put(d.getType() + ":" + d.getProductName());
        r.put("inputs", ins);
        JSONObject per = o(); int good = 0;
        for (int src : new int[]{MediaRecorder.AudioSource.MIC, MediaRecorder.AudioSource.VOICE_COMMUNICATION, MediaRecorder.AudioSource.CAMCORDER}) {
            int rate = 48000; int min = AudioRecord.getMinBufferSize(rate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
            JSONObject x = o();
            try {
                AudioRecord rec = new AudioRecord(src, rate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT, Math.max(min, 9600));
                if (rec.getState() != AudioRecord.STATE_INITIALIZED) { x.put("error", "初始化失败"); per.put(String.valueOf(src), x); rec.release(); continue; }
                short[] b = new short[rate / 10]; long total = 0; double sq = 0; int peak = 0;
                rec.startRecording(); long t0 = SystemClock.elapsedRealtime();
                while (SystemClock.elapsedRealtime() - t0 < 1500) { int k = rec.read(b, 0, b.length); if (k < 0) { x.put("readErr", k); break; } total += k; for (int i = 0; i < k; i++) { sq += b[i] * (double) b[i]; peak = Math.max(peak, Math.abs(b[i])); } }
                long el = SystemClock.elapsedRealtime() - t0;
                rec.stop(); rec.release();
                x.put("samples", total).put("expect", el * rate / 1000).put("rms", total > 0 ? Math.round(Math.sqrt(sq / total)) : 0).put("peak", peak);
                if (total > el * rate / 1000 * 0.7) good++;
            } catch (Throwable e) { x.put("error", e.getClass().getSimpleName() + ": " + e.getMessage()); }
            per.put(src == 1 ? "mic" : src == 7 ? "voiceCall" : "camcorder", x);
        }
        r.put("per", per).put("ok", good == 3 ? "ok" : good > 0 ? "warn" : "fail");
        return r;
    }

    // ---------- 编解码：列出来，再真编 30 帧、解 30 帧 ----------
    JSONObject codecs() throws Exception {
        JSONObject r = o(); JSONObject list = o();
        String[] mimes = {"video/avc", "video/hevc", "video/x-vnd.on2.vp8", "video/x-vnd.on2.vp9", "video/av01", "audio/mp4a-latm", "audio/opus", "audio/flac", "audio/mpeg"};
        MediaCodecInfo[] infos = new MediaCodecList(MediaCodecList.REGULAR_CODECS).getCodecInfos();
        for (String m : mimes) {
            JSONArray enc = new JSONArray(), dec = new JSONArray();
            for (MediaCodecInfo ci : infos) for (String t : ci.getSupportedTypes()) if (t.equalsIgnoreCase(m)) (ci.isEncoder() ? enc : dec).put(ci.getName() + (ci.isHardwareAccelerated() ? "(硬)" : ""));
            list.put(m, o().put("enc", enc).put("dec", dec));
        }
        r.put("list", list);
        JSONObject rt = o(); int pass = 0, tried = 0;
        for (String m : new String[]{"video/avc", "video/hevc", "video/x-vnd.on2.vp8", "video/x-vnd.on2.vp9", "video/av01"}) {
            JSONObject l = list.getJSONObject(m);
            if (l.getJSONArray("enc").length() == 0 || l.getJSONArray("dec").length() == 0) { rt.put(m, "没有编码器或解码器"); continue; }
            tried++;
            try { JSONObject x = roundTrip(m); rt.put(m, x); if (x.optInt("decoded") >= 25) pass++; }
            catch (Throwable e) { rt.put(m, "失败 " + e.getClass().getSimpleName() + ": " + e.getMessage()); }
        }
        r.put("roundTrip", rt);
        boolean avc = rt.optJSONObject("video/avc") != null && rt.getJSONObject("video/avc").optInt("decoded") >= 25;
        r.put("ok", avc && pass == tried ? "ok" : avc ? "warn" : "fail");
        return r;
    }

    JSONObject roundTrip(String mime) throws Exception {
        int w = 640, h = 480, n = 30;
        MediaFormat f = MediaFormat.createVideoFormat(mime, w, h);
        f.setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatYUV420Flexible);
        f.setInteger(MediaFormat.KEY_BIT_RATE, 2_000_000); f.setInteger(MediaFormat.KEY_FRAME_RATE, 30); f.setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 1);
        MediaCodec enc = MediaCodec.createEncoderByType(mime);
        JSONObject r = o().put("encoder", enc.getName());
        enc.configure(f, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE); enc.start();
        List<byte[]> pk = new ArrayList<>(); List<Long> pts = new ArrayList<>(); List<Integer> fl = new ArrayList<>(); MediaFormat outFmt = null;
        MediaCodec.BufferInfo bi = new MediaCodec.BufferInfo(); int fed = 0; boolean eos = false; long t0 = SystemClock.elapsedRealtime();
        while (!eos && SystemClock.elapsedRealtime() - t0 < 15000) {
            if (fed <= n) {
                int ii = enc.dequeueInputBuffer(5000);
                if (ii >= 0) {
                    if (fed == n) { enc.queueInputBuffer(ii, 0, 0, fed * 33333L, MediaCodec.BUFFER_FLAG_END_OF_STREAM); fed++; }
                    else {
                        Image im = enc.getInputImage(ii);
                        Image.Plane[] p = im.getPlanes();
                        for (int pl = 0; pl < 3; pl++) {
                            ByteBuffer bb = p[pl].getBuffer(); int rs = p[pl].getRowStride(), ps = p[pl].getPixelStride(); int pw = pl == 0 ? w : w / 2, ph = pl == 0 ? h : h / 2;
                            for (int y = 0; y < ph; y++) for (int x = 0; x < pw; x++) bb.put(y * rs + x * ps, (byte) (pl == 0 ? (x + y + fed * 4) : 128 + (pl == 1 ? 40 : -40)));
                        }
                        enc.queueInputBuffer(ii, 0, w * h * 3 / 2, fed * 33333L, 0); fed++;
                    }
                }
            }
            int oi = enc.dequeueOutputBuffer(bi, 5000);
            if (oi == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED) outFmt = enc.getOutputFormat();
            else if (oi >= 0) {
                ByteBuffer ob = enc.getOutputBuffer(oi); byte[] b = new byte[bi.size]; ob.position(bi.offset); ob.get(b);
                if (bi.size > 0) { pk.add(b); pts.add(bi.presentationTimeUs); fl.add(bi.flags); }
                if ((bi.flags & MediaCodec.BUFFER_FLAG_END_OF_STREAM) != 0) eos = true;
                enc.releaseOutputBuffer(oi, false);
            }
        }
        enc.stop(); enc.release();
        long bytes = 0; for (byte[] b : pk) bytes += b.length;
        r.put("encodeMs", SystemClock.elapsedRealtime() - t0).put("packets", pk.size()).put("bytes", bytes);
        if (outFmt == null) throw new IllegalStateException("编码器没给输出格式");
        MediaFormat df = MediaFormat.createVideoFormat(mime, w, h);
        for (String k : new String[]{"csd-0", "csd-1", "csd-2"}) if (outFmt.containsKey(k)) df.setByteBuffer(k, outFmt.getByteBuffer(k));
        MediaCodec dec = MediaCodec.createDecoderByType(mime);
        r.put("decoder", dec.getName());
        dec.configure(df, null, null, 0); dec.start();
        int fedD = 0, decoded = 0; eos = false; long t1 = SystemClock.elapsedRealtime();
        while (!eos && SystemClock.elapsedRealtime() - t1 < 15000) {
            if (fedD <= pk.size()) {
                int ii = dec.dequeueInputBuffer(5000);
                if (ii >= 0) {
                    if (fedD == pk.size()) { dec.queueInputBuffer(ii, 0, 0, 0, MediaCodec.BUFFER_FLAG_END_OF_STREAM); fedD++; }
                    else {
                        int flag = fl.get(fedD) & MediaCodec.BUFFER_FLAG_CODEC_CONFIG;
                        ByteBuffer ib = dec.getInputBuffer(ii); ib.clear(); ib.put(pk.get(fedD)); dec.queueInputBuffer(ii, 0, pk.get(fedD).length, pts.get(fedD), flag); fedD++;
                    }
                }
            }
            int oi = dec.dequeueOutputBuffer(bi, 5000);
            if (oi >= 0) { if (bi.size > 0 || (bi.flags & MediaCodec.BUFFER_FLAG_END_OF_STREAM) == 0) decoded++; if ((bi.flags & MediaCodec.BUFFER_FLAG_END_OF_STREAM) != 0) { eos = true; if (bi.size == 0) decoded--; } dec.releaseOutputBuffer(oi, false); }
        }
        dec.stop(); dec.release();
        r.put("decodeMs", SystemClock.elapsedRealtime() - t1).put("decoded", Math.max(0, decoded));
        return r;
    }

    // ---------- 定位 ----------
    JSONObject location() throws Exception {
        LocationManager lm = getSystemService(LocationManager.class);
        JSONObject r = o().put("enabled", lm.isLocationEnabled()).put("providers", new JSONArray(lm.getAllProviders()))
                .put("enabledProviders", new JSONArray(lm.getProviders(true)));
        JSONObject per = o(); int got = 0;
        for (String p : new String[]{LocationManager.GPS_PROVIDER, LocationManager.NETWORK_PROVIDER, LocationManager.FUSED_PROVIDER}) {
            if (!lm.getAllProviders().contains(p)) { per.put(p, "没有"); continue; }
            final BlockingQueue<Object> q = new LinkedBlockingQueue<>();
            try {
                lm.getCurrentLocation(p, null, getMainExecutor(), loc -> q.add(loc == null ? "null" : loc));
                Object x = q.poll(p.equals("gps") ? 25 : 12, TimeUnit.SECONDS);
                if (x instanceof Location) {
                    Location l = (Location) x; got++;
                    per.put(p, o().put("lat", Math.round(l.getLatitude() * 100) / 100.0).put("lon", Math.round(l.getLongitude() * 100) / 100.0)
                            .put("acc", l.getAccuracy()).put("ageS", (SystemClock.elapsedRealtimeNanos() - l.getElapsedRealtimeNanos()) / 1_000_000_000L)
                            .put("mock", l.isMock()).put("alt", l.hasAltitude()).put("speed", l.hasSpeed()));
                } else per.put(p, x == null ? "超时没结果" : String.valueOf(x));
            } catch (Throwable e) { per.put(p, "失败 " + e.getClass().getSimpleName()); }
        }
        Location last = lm.getLastKnownLocation(LocationManager.GPS_PROVIDER);
        r.put("per", per).put("lastGps", last != null);
        try { GnssCapabilities gc = lm.getGnssCapabilities(); r.put("gnssHw", lm.getGnssHardwareModelName()).put("gnssYear", lm.getGnssYearOfHardware()); } catch (Throwable ignored) { }
        r.put("ok", got >= 2 ? "ok" : got == 1 ? "warn" : "fail");
        return r;
    }

    // ---------- 存储：写 64MB、读回、校验 ----------
    JSONObject storage() throws Exception {
        JSONObject r = o();
        File f = new File(getFilesDir(), "probe.bin");
        byte[] blk = new byte[1 << 20]; new Random(7).nextBytes(blk);
        MessageDigest md = MessageDigest.getInstance("SHA-256");
        long t = SystemClock.elapsedRealtime();
        try (FileOutputStream out = new FileOutputStream(f)) { for (int i = 0; i < 64; i++) { out.write(blk); md.update(blk); } out.getFD().sync(); }
        long wms = Math.max(1, SystemClock.elapsedRealtime() - t); byte[] h1 = md.digest();
        // 读之前丢页缓存做不到（没权限），读的速度只作参考
        md.reset(); t = SystemClock.elapsedRealtime();
        try (FileInputStream in = new FileInputStream(f)) { byte[] b = new byte[1 << 20]; int k; while ((k = in.read(b)) > 0) md.update(b, 0, k); }
        long rms = Math.max(1, SystemClock.elapsedRealtime() - t); boolean same = Arrays.equals(h1, md.digest()); f.delete();
        // 小文件：1000 个 4KB 文件建删（数据库、缓存类 App 的常见负载）
        File dir = new File(getCacheDir(), "small"); dir.mkdirs(); byte[] s4 = new byte[4096]; t = SystemClock.elapsedRealtime();
        for (int i = 0; i < 1000; i++) try (FileOutputStream o = new FileOutputStream(new File(dir, "f" + i))) { o.write(s4); }
        for (File x : dir.listFiles()) x.delete(); dir.delete();
        long sms = SystemClock.elapsedRealtime() - t;
        // SQLite
        t = SystemClock.elapsedRealtime();
        android.database.sqlite.SQLiteDatabase db = openOrCreateDatabase("probe.db", MODE_PRIVATE, null);
        db.execSQL("create table if not exists t(a integer,b text)"); db.beginTransaction();
        for (int i = 0; i < 5000; i++) db.execSQL("insert into t values(?,?)", new Object[]{i, "x" + i});
        db.setTransactionSuccessful(); db.endTransaction();
        android.database.Cursor c = db.rawQuery("select count(*) from t", null); c.moveToFirst(); int rows = c.getInt(0); c.close(); db.close(); deleteDatabase("probe.db");
        long dbms = SystemClock.elapsedRealtime() - t;
        File ext = getExternalFilesDir(null); boolean extOk = false;
        if (ext != null) { File e = new File(ext, "p.bin"); try (FileOutputStream o = new FileOutputStream(e)) { o.write(blk); extOk = e.length() == blk.length; } e.delete(); }
        StatFs st = new StatFs(getFilesDir().getPath());
        r.put("writeMBps", 64000 / wms).put("readMBps", 64000 / rms).put("checksumOk", same).put("smallFiles1000Ms", sms)
         .put("sqlite5000Ms", dbms).put("sqliteRows", rows).put("externalOk", extOk).put("externalState", Environment.getExternalStorageState())
         .put("freeGB", st.getAvailableBytes() >> 30).put("totalGB", st.getTotalBytes() >> 30);
        r.put("ok", same && rows == 5000 && extOk ? "ok" : "fail");
        return r;
    }

    JSONObject mediaStore() throws Exception {
        ContentResolver cr = getContentResolver();
        ContentValues v = new ContentValues();
        v.put(MediaStore.Images.Media.DISPLAY_NAME, "pp-probe-" + System.currentTimeMillis() + ".png");
        v.put(MediaStore.Images.Media.MIME_TYPE, "image/png");
        v.put(MediaStore.Images.Media.RELATIVE_PATH, Environment.DIRECTORY_PICTURES + "/PPProbe");
        Uri u = cr.insert(MediaStore.Images.Media.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY), v);
        if (u == null) return ok(false).put("error", "插入失败");
        Bitmap bm = Bitmap.createBitmap(64, 64, Bitmap.Config.ARGB_8888); bm.eraseColor(Color.BLUE);
        try (OutputStream o = cr.openOutputStream(u)) { bm.compress(Bitmap.CompressFormat.PNG, 100, o); }
        Bitmap back; try (InputStream in = cr.openInputStream(u)) { back = BitmapFactory.decodeStream(in); }
        android.database.Cursor c = cr.query(u, new String[]{MediaStore.Images.Media.SIZE}, null, null, null);
        long size = 0; if (c != null && c.moveToFirst()) size = c.getLong(0); if (c != null) c.close();
        int del = cr.delete(u, null, null);
        boolean good = back != null && back.getPixel(5, 5) == Color.BLUE && del == 1;
        return ok(good).put("size", size).put("deleted", del);
    }

    // ---------- 密钥库 ----------
    JSONObject keystore() throws Exception {
        JSONObject r = o();
        KeyGenerator kg = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        kg.init(new KeyGenParameterSpec.Builder("pp-aes", KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build());
        long t = SystemClock.elapsedRealtime();
        SecretKey k = kg.generateKey();
        Cipher c = Cipher.getInstance("AES/GCM/NoPadding"); c.init(Cipher.ENCRYPT_MODE, k);
        byte[] ct = c.doFinal("hello probe".getBytes("UTF-8"));
        Cipher d = Cipher.getInstance("AES/GCM/NoPadding"); d.init(Cipher.DECRYPT_MODE, k, new GCMParameterSpec(128, c.getIV()));
        boolean aes = "hello probe".equals(new String(d.doFinal(ct), "UTF-8"));
        r.put("aes", aes).put("aesMs", SystemClock.elapsedRealtime() - t);
        KeyPairGenerator kpg = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore");
        kpg.initialize(new KeyGenParameterSpec.Builder("pp-ec", KeyProperties.PURPOSE_SIGN | KeyProperties.PURPOSE_VERIFY)
                .setAlgorithmParameterSpec(new ECGenParameterSpec("secp256r1")).setDigests(KeyProperties.DIGEST_SHA256).build());
        t = SystemClock.elapsedRealtime(); KeyPair kp = kpg.generateKeyPair();
        java.security.Signature s = java.security.Signature.getInstance("SHA256withECDSA"); s.initSign(kp.getPrivate()); s.update(new byte[32]); byte[] sig = s.sign();
        java.security.Signature v = java.security.Signature.getInstance("SHA256withECDSA"); v.initVerify(kp.getPublic()); v.update(new byte[32]);
        boolean ec = v.verify(sig);
        r.put("ec", ec).put("ecMs", SystemClock.elapsedRealtime() - t);
        KeyStore ks = KeyStore.getInstance("AndroidKeyStore"); ks.load(null); ks.deleteEntry("pp-aes"); ks.deleteEntry("pp-ec");
        r.put("strongboxFeature", getPackageManager().hasSystemFeature(PackageManager.FEATURE_STRONGBOX_KEYSTORE));
        r.put("ok", aes && ec ? "ok" : "fail");
        return r;
    }

    // ---------- 通知 ----------
    JSONObject notification() throws Exception {
        NotificationManager nm = getSystemService(NotificationManager.class);
        nm.createNotificationChannel(new NotificationChannel("pp", "probe", NotificationManager.IMPORTANCE_DEFAULT));
        Notification n = new Notification.Builder(this, "pp").setSmallIcon(android.R.drawable.ic_dialog_info).setContentTitle("probe").setContentText("test").build();
        nm.notify(42, n); Thread.sleep(800);
        boolean found = false; for (StatusBarNotification s : nm.getActiveNotifications()) if (s.getId() == 42) found = true;
        nm.cancel(42);
        return ok(found).put("enabled", nm.areNotificationsEnabled());
    }

    JSONObject job() throws Exception {
        JobScheduler js = getSystemService(JobScheduler.class);
        int res = js.schedule(new JobInfo.Builder(7, new ComponentName(this, Job.class)).setOverrideDeadline(1000).build());
        long t = SystemClock.elapsedRealtime();
        boolean ran = JOB.await(20, TimeUnit.SECONDS);
        return ok(res == JobScheduler.RESULT_SUCCESS && ran).put("latencyMs", SystemClock.elapsedRealtime() - t);
    }

    JSONObject alarm() throws Exception {
        final CountDownLatch l = new CountDownLatch(1);
        String act = "test.qphone.probe.ALARM";
        BroadcastReceiver br = new BroadcastReceiver() { public void onReceive(Context c, Intent i) { l.countDown(); } };
        registerReceiver(br, new IntentFilter(act), Context.RECEIVER_NOT_EXPORTED);
        PendingIntent pi = PendingIntent.getBroadcast(this, 1, new Intent(act).setPackage(getPackageName()), PendingIntent.FLAG_IMMUTABLE);
        AlarmManager am = getSystemService(AlarmManager.class);
        long t = SystemClock.elapsedRealtime();
        am.setWindow(AlarmManager.ELAPSED_REALTIME_WAKEUP, t + 2000, 1000, pi);
        boolean fired = l.await(20, TimeUnit.SECONDS);
        unregisterReceiver(br);
        return ok(fired).put("delayMs", SystemClock.elapsedRealtime() - t).put("exactAllowed", am.canScheduleExactAlarms());
    }

    JSONObject vibrator() throws Exception {
        VibratorManager vm = getSystemService(VibratorManager.class);
        Vibrator v = vm.getDefaultVibrator();
        JSONObject r = o().put("has", v.hasVibrator()).put("amplitude", v.hasAmplitudeControl()).put("ids", vm.getVibratorIds().length);
        if (v.hasVibrator()) v.vibrate(VibrationEffect.createOneShot(150, VibrationEffect.DEFAULT_AMPLITUDE));
        return r.put("ok", v.hasVibrator() ? "ok" : "fail");
    }

    JSONObject nfc() throws Exception {
        NfcAdapter a = NfcAdapter.getDefaultAdapter(this);
        boolean feat = getPackageManager().hasSystemFeature(PackageManager.FEATURE_NFC);
        JSONObject r = o().put("feature", feat).put("adapter", a != null).put("enabled", a != null && a.isEnabled());
        return r.put("ok", !feat ? "warn" : a != null && a.isEnabled() ? "ok" : "fail");
    }

    JSONObject bluetooth() throws Exception {
        BluetoothManager bm = getSystemService(BluetoothManager.class);
        BluetoothAdapter a = bm == null ? null : bm.getAdapter();
        JSONObject r = o().put("feature", getPackageManager().hasSystemFeature(PackageManager.FEATURE_BLUETOOTH))
                .put("le", getPackageManager().hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE)).put("adapter", a != null);
        if (a == null) return r.put("ok", "fail");
        r.put("enabled", a.isEnabled()).put("state", a.getState()).put("name", a.getName() != null);
        final AtomicInteger seen = new AtomicInteger(); boolean scanned = false;
        BluetoothLeScanner sc = a.getBluetoothLeScanner();
        if (sc != null) {
            ScanCallback cb = new ScanCallback() { public void onScanResult(int t, android.bluetooth.le.ScanResult res) { seen.incrementAndGet(); } public void onScanFailed(int e) { seen.set(-e); } };
            sc.startScan(cb); Thread.sleep(3000); sc.stopScan(cb); scanned = seen.get() >= 0;
        }
        r.put("leScanner", sc != null).put("scanOk", scanned).put("scanResults", seen.get()).put("advertiser", a.getBluetoothLeAdvertiser() != null)
         .put("bonded", a.getBondedDevices() == null ? -1 : a.getBondedDevices().size());
        return r.put("ok", a.isEnabled() && sc != null && scanned ? "ok" : a.isEnabled() ? "warn" : "fail");
    }

    JSONObject wifi() throws Exception {
        WifiManager wm = getSystemService(WifiManager.class);
        WifiInfo wi = wm.getConnectionInfo();
        JSONObject r = o().put("enabled", wm.isWifiEnabled()).put("ssidVisible", wi != null && wi.getSSID() != null && !wi.getSSID().contains("unknown"))
                .put("rssi", wi == null ? 0 : wi.getRssi()).put("linkMbps", wi == null ? 0 : wi.getLinkSpeed()).put("freq", wi == null ? 0 : wi.getFrequency())
                .put("scanResults", wm.getScanResults().size()).put("5g", wm.is5GHzBandSupported());
        return r.put("ok", wm.isWifiEnabled() && wi != null && wi.getNetworkId() != -1 ? "ok" : wm.isWifiEnabled() ? "warn" : "fail");
    }

    JSONObject telephony() throws Exception {
        TelephonyManager tm = getSystemService(TelephonyManager.class);
        JSONObject r = o().put("feature", getPackageManager().hasSystemFeature(PackageManager.FEATURE_TELEPHONY)).put("simState", tm.getSimState())
                .put("phoneType", tm.getPhoneType()).put("operator", tm.getNetworkOperatorName()).put("simOperator", tm.getSimOperatorName())
                .put("simCountry", tm.getSimCountryIso()).put("netCountry", tm.getNetworkCountryIso());
        try { r.put("dataState", tm.getDataState()).put("netType", tm.getDataNetworkType()).put("voiceCapable", tm.isVoiceCapable()).put("smsCapable", tm.isSmsCapable()); }
        catch (Throwable e) { r.put("permErr", e.getClass().getSimpleName()); }
        return r.put("ok", tm.getSimState() == TelephonyManager.SIM_STATE_READY ? "ok" : "warn");
    }

    JSONObject battery() throws Exception {
        Intent b = registerReceiver(null, new IntentFilter(Intent.ACTION_BATTERY_CHANGED));
        BatteryManager bm = getSystemService(BatteryManager.class);
        int lvl = b.getIntExtra(BatteryManager.EXTRA_LEVEL, -1), scale = b.getIntExtra(BatteryManager.EXTRA_SCALE, 100);
        int temp = b.getIntExtra(BatteryManager.EXTRA_TEMPERATURE, -1);
        JSONObject r = o().put("level", lvl * 100 / Math.max(1, scale)).put("status", b.getIntExtra(BatteryManager.EXTRA_STATUS, -1))
                .put("plugged", b.getIntExtra(BatteryManager.EXTRA_PLUGGED, -1)).put("tempC", temp / 10.0).put("voltage", b.getIntExtra(BatteryManager.EXTRA_VOLTAGE, -1))
                .put("health", b.getIntExtra(BatteryManager.EXTRA_HEALTH, -1)).put("present", b.getBooleanExtra(BatteryManager.EXTRA_PRESENT, false))
                .put("capacityProp", bm.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY)).put("currentNowUa", bm.getIntProperty(BatteryManager.BATTERY_PROPERTY_CURRENT_NOW))
                .put("powerSave", getSystemService(PowerManager.class).isPowerSaveMode());
        int cap = bm.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY);
        boolean good = lvl > 0 && temp > 100 && temp < 500 && b.getBooleanExtra(BatteryManager.EXTRA_PRESENT, false) && Math.abs(cap - lvl * 100 / Math.max(1, scale)) <= 2;
        return r.put("ok", good ? "ok" : "warn");
    }

    JSONObject clipboard() throws Exception {
        final BlockingQueue<Object> q = new LinkedBlockingQueue<>();
        ui.post(() -> {
            try {
                ClipboardManager cm = getSystemService(ClipboardManager.class);
                cm.setPrimaryClip(ClipData.newPlainText("p", "probe-123"));
                ClipData c = cm.getPrimaryClip();
                q.add(c != null && c.getItemCount() > 0 && "probe-123".contentEquals(c.getItemAt(0).getText()));
            } catch (Throwable e) { q.add(e.getClass().getSimpleName()); }
        });
        Object x = q.poll(4, TimeUnit.SECONDS);
        return ok(Boolean.TRUE.equals(x)).put("result", String.valueOf(x));
    }

    JSONObject ime() throws Exception {
        InputMethodManager im = getSystemService(InputMethodManager.class);
        JSONArray a = new JSONArray(); for (InputMethodInfo i : im.getEnabledInputMethodList()) a.put(i.getId());
        String def = Settings.Secure.getString(getContentResolver(), Settings.Secure.DEFAULT_INPUT_METHOD);
        return ok(a.length() > 0 && def != null).put("enabled", a).put("default", def)
                .put("keyboards", getResources().getConfiguration().keyboard);
    }

    // ---------- 网页内核（很多 App 里内嵌网页）----------
    JSONObject webview() throws Exception {
        final BlockingQueue<Object> q = new LinkedBlockingQueue<>();
        final AtomicReference<WebView> ref = new AtomicReference<>();
        ui.post(() -> {
            try {
                WebView w = new WebView(this); ref.set(w);
                w.getSettings().setJavaScriptEnabled(true); w.getSettings().setDomStorageEnabled(true);
                w.addJavascriptInterface(new Object() { @JavascriptInterface public void done(String s) { q.add(s); } }, "pp");
                w.setWebViewClient(new WebViewClient());
                addContentView(w, new ViewGroup.LayoutParams(400, 400));
                String js = "<script>function go(){var r={};try{var c=document.createElement('canvas');var g=c.getContext('webgl2')||c.getContext('webgl');r.webgl=!!g;" +
                        "if(g){r.webglRenderer=!!g.getParameter(g.RENDERER);}}catch(e){r.webgl='err'}" +
                        "r.wasm=typeof WebAssembly=='object';r.audio=typeof AudioContext=='function';r.rtc=typeof RTCPeerConnection=='function';" +
                        "r.worker=typeof Worker=='function';r.idb=!!window.indexedDB;r.ls=(function(){try{localStorage.x=1;return localStorage.x=='1'}catch(e){return false}})();" +
                        "r.crypto=!!(window.crypto&&crypto.subtle);r.touch=navigator.maxTouchPoints;r.lang=navigator.language;r.cores=navigator.hardwareConcurrency;" +
                        "var t=performance.now();var s=0;for(var i=0;i<3e7;i++)s+=i%7;r.js30mMs=Math.round(performance.now()-t);" +
                        "fetch('https://www.google.com/generate_204',{mode:'no-cors'}).then(function(){r.fetch=true}).catch(function(){r.fetch=false}).finally(function(){pp.done(JSON.stringify(r))});}" +
                        "setTimeout(go,100)</script>";
                w.loadDataWithBaseURL("https://example.com/", "<html><body>probe" + js + "</body></html>", "text/html", "utf-8", null);
            } catch (Throwable e) { q.add("ERR " + e); }
        });
        Object x = q.poll(25, TimeUnit.SECONDS);
        ui.post(() -> { WebView w = ref.get(); if (w != null) { ((ViewGroup) w.getParent()).removeView(w); w.destroy(); } });
        PackageInfo wv = WebView.getCurrentWebViewPackage();
        JSONObject r = o().put("package", wv == null ? "无" : wv.packageName + " " + wv.versionName);
        if (!(x instanceof String) || ((String) x).startsWith("ERR")) return r.put("ok", "fail").put("error", String.valueOf(x));
        JSONObject js = new JSONObject((String) x); r.put("js", js);
        boolean good = js.optBoolean("webgl") && js.optBoolean("wasm") && js.optBoolean("fetch") && js.optBoolean("ls") && js.optBoolean("idb");
        return r.put("ok", good ? "ok" : "warn");
    }

    // ---------- 常用跳转有没有 App 接 ----------
    JSONObject intents() throws Exception {
        PackageManager pm = getPackageManager();
        Object[][] list = {
            {"浏览网页", new Intent(Intent.ACTION_VIEW, Uri.parse("https://www.google.com"))},
            {"分享文字", new Intent(Intent.ACTION_SEND).setType("text/plain")},
            {"拍照", new Intent(MediaStore.ACTION_IMAGE_CAPTURE)},
            {"录像", new Intent(MediaStore.ACTION_VIDEO_CAPTURE)},
            {"选图片", new Intent(Intent.ACTION_GET_CONTENT).setType("image/*")},
            {"相册选图", new Intent(MediaStore.ACTION_PICK_IMAGES)},
            {"拨号", new Intent(Intent.ACTION_DIAL, Uri.parse("tel:10086"))},
            {"发短信", new Intent(Intent.ACTION_SENDTO, Uri.parse("smsto:10086"))},
            {"发邮件", new Intent(Intent.ACTION_SENDTO, Uri.parse("mailto:a@b.c"))},
            {"地图", new Intent(Intent.ACTION_VIEW, Uri.parse("geo:0,0?q=cafe"))},
            {"设置", new Intent(Settings.ACTION_SETTINGS)},
            {"WiFi 设置", new Intent(Settings.ACTION_WIFI_SETTINGS)},
            {"定位设置", new Intent(Settings.ACTION_LOCATION_SOURCE_SETTINGS)},
            {"应用详情", new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:" + getPackageName()))},
            {"商店详情", new Intent(Intent.ACTION_VIEW, Uri.parse("market://details?id=com.google.android.gms"))},
            {"语音识别", new Intent(android.speech.RecognizerIntent.ACTION_RECOGNIZE_SPEECH)},
            {"文件管理", new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*")},
            {"日历", new Intent(Intent.ACTION_INSERT).setData(CalendarContract.Events.CONTENT_URI)},
            {"联系人", new Intent(Intent.ACTION_PICK, ContactsContract.Contacts.CONTENT_URI)},
            {"看视频", new Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse("https://x/y.mp4"), "video/mp4")},
            {"看 PDF", new Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse("content://x/y.pdf"), "application/pdf")},
        };
        JSONObject r = o(); int miss = 0; JSONArray missing = new JSONArray();
        for (Object[] it : list) {
            ResolveInfo ri = pm.resolveActivity((Intent) it[1], PackageManager.MATCH_DEFAULT_ONLY);
            List<ResolveInfo> all = pm.queryIntentActivities((Intent) it[1], 0);
            String who = all.isEmpty() ? "没有" : all.size() + "个 " + all.get(0).activityInfo.packageName;
            r.put((String) it[0], who);
            if (all.isEmpty()) { miss++; missing.put(it[0]); }
        }
        return r.put("missing", missing).put("ok", miss == 0 ? "ok" : "warn");
    }

    JSONObject providers() throws Exception {
        JSONObject r = o(); int bad = 0;
        Object[][] us = {{"联系人", ContactsContract.Contacts.CONTENT_URI}, {"日历", CalendarContract.Calendars.CONTENT_URI},
                {"图片", MediaStore.Images.Media.EXTERNAL_CONTENT_URI}, {"视频", MediaStore.Video.Media.EXTERNAL_CONTENT_URI},
                {"音频", MediaStore.Audio.Media.EXTERNAL_CONTENT_URI}, {"下载", MediaStore.Downloads.EXTERNAL_CONTENT_URI},
                {"用户词典", UserDictionary.Words.CONTENT_URI}, {"系统设置", Settings.System.CONTENT_URI}};
        for (Object[] u : us) {
            try { android.database.Cursor c = getContentResolver().query((Uri) u[1], null, null, null, null); r.put((String) u[0], c == null ? "null" : "可读 " + c.getCount()); if (c == null) bad++; else c.close(); }
            catch (SecurityException e) { r.put((String) u[0], "无权限"); }
            catch (Throwable e) { r.put((String) u[0], "失败 " + e.getClass().getSimpleName()); bad++; }
        }
        return r.put("ok", bad == 0 ? "ok" : "fail");
    }

    // ---------- 装了什么、系统说自己有什么功能 ----------
    JSONObject packages() throws Exception {
        PackageManager pm = getPackageManager(); JSONObject r = o(); JSONObject ver = o();
        for (String p : new String[]{"com.google.android.gms", "com.android.vending", "com.google.android.gsf", "com.android.chrome", "com.google.android.webview",
                "com.google.android.tts", "com.google.android.googlequicksearchbox", "com.google.android.apps.maps", "com.google.android.youtube", "com.google.android.inputmethod.latin"}) {
            try { PackageInfo pi = pm.getPackageInfo(p, 0); ver.put(p, pi.versionName + (pi.applicationInfo.enabled ? "" : "（停用）")); } catch (Exception e) { ver.put(p, "没装"); }
        }
        r.put("versions", ver).put("installed", pm.getInstalledPackages(0).size());
        JSONObject fe = o();
        for (String f : new String[]{PackageManager.FEATURE_CAMERA, PackageManager.FEATURE_CAMERA_FRONT, PackageManager.FEATURE_CAMERA_AUTOFOCUS, PackageManager.FEATURE_CAMERA_FLASH,
                PackageManager.FEATURE_LOCATION_GPS, PackageManager.FEATURE_LOCATION_NETWORK, PackageManager.FEATURE_MICROPHONE, PackageManager.FEATURE_NFC,
                PackageManager.FEATURE_BLUETOOTH_LE, PackageManager.FEATURE_WIFI, PackageManager.FEATURE_TELEPHONY, PackageManager.FEATURE_SENSOR_ACCELEROMETER,
                PackageManager.FEATURE_SENSOR_GYROSCOPE, PackageManager.FEATURE_SENSOR_COMPASS, PackageManager.FEATURE_SENSOR_LIGHT, PackageManager.FEATURE_SENSOR_PROXIMITY,
                PackageManager.FEATURE_SENSOR_BAROMETER, PackageManager.FEATURE_SENSOR_STEP_COUNTER, PackageManager.FEATURE_TOUCHSCREEN_MULTITOUCH_JAZZHAND,
                PackageManager.FEATURE_FINGERPRINT, PackageManager.FEATURE_USB_HOST, PackageManager.FEATURE_AUDIO_OUTPUT, PackageManager.FEATURE_VULKAN_HARDWARE_VERSION,
                PackageManager.FEATURE_OPENGLES_EXTENSION_PACK, PackageManager.FEATURE_WEBVIEW, PackageManager.FEATURE_PICTURE_IN_PICTURE, PackageManager.FEATURE_VERIFIED_BOOT})
            fe.put(f.replace("android.hardware.", "").replace("android.software.", ""), pm.hasSystemFeature(f));
        r.put("features", fe);
        // 系统说有、实际拿不到的：App 会按「有」去用，用的时候出错
        JSONArray mismatch = new JSONArray(); SensorManager sm = getSystemService(SensorManager.class);
        Object[][] pairs = {{PackageManager.FEATURE_SENSOR_ACCELEROMETER, Sensor.TYPE_ACCELEROMETER}, {PackageManager.FEATURE_SENSOR_GYROSCOPE, Sensor.TYPE_GYROSCOPE},
                {PackageManager.FEATURE_SENSOR_COMPASS, Sensor.TYPE_MAGNETIC_FIELD}, {PackageManager.FEATURE_SENSOR_LIGHT, Sensor.TYPE_LIGHT},
                {PackageManager.FEATURE_SENSOR_PROXIMITY, Sensor.TYPE_PROXIMITY}, {PackageManager.FEATURE_SENSOR_BAROMETER, Sensor.TYPE_PRESSURE},
                {PackageManager.FEATURE_SENSOR_STEP_COUNTER, Sensor.TYPE_STEP_COUNTER}};
        for (Object[] p : pairs) { boolean f = pm.hasSystemFeature((String) p[0]); boolean s = sm.getDefaultSensor((Integer) p[1]) != null; if (f != s) mismatch.put(p[0] + " 功能=" + f + " 传感器=" + s); }
        int cams = getSystemService(CameraManager.class).getCameraIdList().length;
        if (pm.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY) != (cams > 0)) mismatch.put("相机 功能与实际数量不符 " + cams);
        if (pm.hasSystemFeature(PackageManager.FEATURE_NFC) != (NfcAdapter.getDefaultAdapter(this) != null)) mismatch.put("NFC 功能与适配器不符");
        boolean flash = false, af = false; CameraManager cmm = getSystemService(CameraManager.class);
        for (String id : cmm.getCameraIdList()) { CameraCharacteristics ch = cmm.getCameraCharacteristics(id); if (Boolean.TRUE.equals(ch.get(CameraCharacteristics.FLASH_INFO_AVAILABLE))) flash = true;
            int[] m = ch.get(CameraCharacteristics.CONTROL_AF_AVAILABLE_MODES); if (m != null) for (int x : m) if (x != 0) af = true; }
        if (pm.hasSystemFeature(PackageManager.FEATURE_CAMERA_FLASH) != flash) mismatch.put("闪光灯 功能=" + pm.hasSystemFeature(PackageManager.FEATURE_CAMERA_FLASH) + " 相机=" + flash);
        if (pm.hasSystemFeature(PackageManager.FEATURE_CAMERA_AUTOFOCUS) != af) mismatch.put("自动对焦 功能=" + pm.hasSystemFeature(PackageManager.FEATURE_CAMERA_AUTOFOCUS) + " 相机=" + af);
        LocationManager lmm = getSystemService(LocationManager.class);
        if (pm.hasSystemFeature(PackageManager.FEATURE_LOCATION_GPS) != lmm.getAllProviders().contains(LocationManager.GPS_PROVIDER)) mismatch.put("GPS 功能=" + pm.hasSystemFeature(PackageManager.FEATURE_LOCATION_GPS) + " 定位源=" + lmm.getAllProviders().contains(LocationManager.GPS_PROVIDER));
        BluetoothManager bmm = getSystemService(BluetoothManager.class);
        if (bmm != null && bmm.getAdapter() != null && pm.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE) != (bmm.getAdapter().getBluetoothLeScanner() != null)) mismatch.put("蓝牙LE 功能=" + pm.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE) + " 实际能扫=" + (bmm.getAdapter().getBluetoothLeScanner() != null));
        r.put("mismatch", mismatch);
        boolean gms = !"没装".equals(ver.optString("com.google.android.gms"));
        return r.put("hasGms", gms).put("ok", mismatch.length() == 0 ? "ok" : "warn");
    }

    JSONObject tts() throws Exception {
        final BlockingQueue<Object> q = new LinkedBlockingQueue<>();
        final AtomicReference<TextToSpeech> ref = new AtomicReference<>();
        ui.post(() -> ref.set(new TextToSpeech(this, st -> q.add(st))));
        Object st = q.poll(10, TimeUnit.SECONDS);
        TextToSpeech t = ref.get();
        JSONObject r = o().put("init", String.valueOf(st));
        if (!Integer.valueOf(TextToSpeech.SUCCESS).equals(st)) { if (t != null) t.shutdown(); return r.put("engines", 0).put("ok", "warn"); }
        r.put("engine", t.getDefaultEngine()).put("engines", t.getEngines().size());
        final BlockingQueue<String> done = new LinkedBlockingQueue<>();
        t.setOnUtteranceProgressListener(new android.speech.tts.UtteranceProgressListener() {
            public void onStart(String id) { } public void onDone(String id) { done.add("done"); } public void onError(String id) { done.add("error"); }
        });
        File f = new File(getCacheDir(), "tts.wav");
        t.setLanguage(Locale.US);
        t.synthesizeToFile("hello probe", null, f, "u1");
        String res = done.poll(12, TimeUnit.SECONDS);
        r.put("synth", String.valueOf(res)).put("wavBytes", f.length()); f.delete(); t.shutdown();
        r.put("speechRecognizer", SpeechRecognizer.isRecognitionAvailable(this));
        return r.put("ok", "done".equals(res) && r.getLong("wavBytes") > 1000 ? "ok" : "warn");
    }

    JSONObject download() throws Exception {
        DownloadManager dm = getSystemService(DownloadManager.class);
        long id = dm.enqueue(new DownloadManager.Request(Uri.parse("https://www.google.com/robots.txt"))
                .setDestinationInExternalFilesDir(this, null, "dl.txt").setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE));
        long t = SystemClock.elapsedRealtime(); int status = 0; long bytes = 0;
        while (SystemClock.elapsedRealtime() - t < 30000) {
            android.database.Cursor c = dm.query(new DownloadManager.Query().setFilterById(id));
            if (c != null && c.moveToFirst()) { status = c.getInt(c.getColumnIndexOrThrow(DownloadManager.COLUMN_STATUS)); bytes = c.getLong(c.getColumnIndexOrThrow(DownloadManager.COLUMN_BYTES_DOWNLOADED_SO_FAR)); }
            if (c != null) c.close();
            if (status == DownloadManager.STATUS_SUCCESSFUL || status == DownloadManager.STATUS_FAILED) break;
            Thread.sleep(500);
        }
        dm.remove(id);
        return ok(status == DownloadManager.STATUS_SUCCESSFUL && bytes > 100).put("status", status).put("bytes", bytes).put("ms", SystemClock.elapsedRealtime() - t);
    }

    JSONObject cpuMem() throws Exception {
        JSONObject r = o();
        int cores = Runtime.getRuntime().availableProcessors();
        long t = System.nanoTime(); double x = 0; for (int i = 1; i < 30_000_000; i++) x += Math.sqrt(i) / i; long one = (System.nanoTime() - t) / 1_000_000;
        final AtomicLong sink = new AtomicLong(); List<Thread> ts = new ArrayList<>(); t = System.nanoTime();
        for (int c = 0; c < cores; c++) { Thread th = new Thread(() -> { double y = 0; for (int i = 1; i < 30_000_000; i++) y += Math.sqrt(i) / i; sink.addAndGet((long) y); }); th.start(); ts.add(th); }
        for (Thread th : ts) th.join(); long multi = (System.nanoTime() - t) / 1_000_000;
        ActivityManager am = getSystemService(ActivityManager.class); ActivityManager.MemoryInfo mi = new ActivityManager.MemoryInfo(); am.getMemoryInfo(mi);
        // 分 256MB 再放掉，看会不会被杀或报错
        long t2 = SystemClock.elapsedRealtime(); List<byte[]> big = new ArrayList<>(); boolean oom = false;
        try { for (int i = 0; i < 16; i++) { byte[] b = new byte[16 << 20]; Arrays.fill(b, (byte) i); big.add(b); } } catch (OutOfMemoryError e) { oom = true; }
        int allocated = big.size() * 16; big.clear();
        r.put("cores", cores).put("single30mMs", one).put("multi30mMs", multi).put("speedup", Math.round(one * cores * 10.0 / Math.max(1, multi)) / 10.0)
         .put("totalMemMB", mi.totalMem >> 20).put("availMemMB", mi.availMem >> 20).put("lowMem", mi.lowMemory).put("memClass", am.getMemoryClass())
         .put("largeMemClass", am.getLargeMemoryClass()).put("heapAllocMB", allocated).put("heapAllocMs", SystemClock.elapsedRealtime() - t2).put("oom", oom).put("sink", x > 0);
        return r.put("ok", !mi.lowMemory && allocated >= 128 ? "ok" : "warn");
    }

    JSONObject fonts() throws Exception {
        Paint p = new Paint(); JSONObject r = o(); int miss = 0;
        String[][] s = {{"emoji", "😀"}, {"新emoji", "🫠"}, {"中文", "中文字"}, {"日文", "ひらがな"}, {"韩文", "한국어"}, {"阿拉伯", "عربي"}, {"泰文", "ไทย"}, {"印地", "हिन्दी"}, {"俄文", "Русский"}, {"希伯来", "עברית"}};
        for (String[] x : s) { boolean h = true; for (int i = 0; i < x[1].length(); ) { int cp = x[1].codePointAt(i); if (!p.hasGlyph(new String(Character.toChars(cp)))) h = false; i += Character.charCount(cp); } r.put(x[0], h); if (!h) miss++; }
        return r.put("ok", miss == 0 ? "ok" : "warn");
    }

    JSONObject biometric() throws Exception {
        android.hardware.biometrics.BiometricManager bm = getSystemService(android.hardware.biometrics.BiometricManager.class);
        KeyguardManager km = getSystemService(KeyguardManager.class);
        int weak = bm.canAuthenticate(android.hardware.biometrics.BiometricManager.Authenticators.BIOMETRIC_WEAK);
        int cred = bm.canAuthenticate(android.hardware.biometrics.BiometricManager.Authenticators.DEVICE_CREDENTIAL);
        return o().put("biometricWeak", weak).put("deviceCredential", cred).put("secure", km.isDeviceSecure()).put("locked", km.isKeyguardLocked())
                .put("fingerprintFeature", getPackageManager().hasSystemFeature(PackageManager.FEATURE_FINGERPRINT)).put("ok", "ok");
    }
    // ---------- 录像：摄像头 + 麦克风录 3 秒 mp4，再读回来、用播放器放 ----------
    JSONObject videoRecord() throws Exception {
        JSONObject r = o();
        CameraManager cm = getSystemService(CameraManager.class);
        String back = null; for (String id : cm.getCameraIdList()) { Integer f = cm.getCameraCharacteristics(id).get(CameraCharacteristics.LENS_FACING); if (f != null && f == 1) { back = id; break; } }
        if (back == null) return r.put("ok", "fail").put("error", "没有后摄");
        File out = new File(getFilesDir(), "rec.mp4"); out.delete();
        MediaRecorder mr = new MediaRecorder(this);
        mr.setAudioSource(MediaRecorder.AudioSource.CAMCORDER); mr.setVideoSource(MediaRecorder.VideoSource.SURFACE);
        mr.setOutputFormat(MediaRecorder.OutputFormat.MPEG_4); mr.setOutputFile(out.getPath());
        mr.setVideoEncoder(MediaRecorder.VideoEncoder.H264); mr.setAudioEncoder(MediaRecorder.AudioEncoder.AAC);
        mr.setVideoSize(1280, 720); mr.setVideoFrameRate(30); mr.setVideoEncodingBitRate(4_000_000); mr.setAudioSamplingRate(44100); mr.setAudioEncodingBitRate(96000);
        final JSONArray ev = new JSONArray();
        mr.setOnErrorListener((m, what, extra) -> ev.put("err " + what + "/" + extra));
        mr.setOnInfoListener((m, what, extra) -> ev.put("info " + what + "/" + extra));
        mr.prepare();
        r.put("events", ev);
        final AtomicInteger camFrames = new AtomicInteger();
        final BlockingQueue<Object> q = new LinkedBlockingQueue<>();
        cm.openCamera(back, new CameraDevice.StateCallback() {
            public void onOpened(CameraDevice d) { q.add(d); }
            public void onDisconnected(CameraDevice d) { q.add("disconnected"); d.close(); }
            public void onError(CameraDevice d, int e) { q.add("error " + e); d.close(); }
        }, bgh);
        Object got = q.poll(8, TimeUnit.SECONDS);
        if (!(got instanceof CameraDevice)) { mr.release(); throw new IllegalStateException("打不开相机：" + got); }
        CameraDevice dev = (CameraDevice) got;
        try {
            Surface sf = mr.getSurface();
            dev.createCaptureSession(Collections.singletonList(sf), new CameraCaptureSession.StateCallback() {
                public void onConfigured(CameraCaptureSession s) { q.add(s); }
                public void onConfigureFailed(CameraCaptureSession s) { q.add("配置失败"); }
            }, bgh);
            got = q.poll(8, TimeUnit.SECONDS);
            if (!(got instanceof CameraCaptureSession)) throw new IllegalStateException("会话：" + got);
            CameraCaptureSession ses = (CameraCaptureSession) got;
            CaptureRequest.Builder rb = dev.createCaptureRequest(CameraDevice.TEMPLATE_RECORD); rb.addTarget(sf);
            ses.setRepeatingRequest(rb.build(), new CameraCaptureSession.CaptureCallback() {
                public void onCaptureCompleted(CameraCaptureSession s, CaptureRequest rq, TotalCaptureResult tr) { camFrames.incrementAndGet(); }
            }, bgh);
            mr.start(); Thread.sleep(3000);
            r.put("camFrames", camFrames.get());
            try { mr.stop(); } catch (RuntimeException e) { r.put("stopError", e.getMessage()); out.delete(); }
            ses.close();
        } finally { dev.close(); mr.release(); }
        r.put("bytes", out.length());
        if (r.has("stopError")) return r.put("ok", "fail");
        MediaMetadataRetriever mm = new MediaMetadataRetriever(); mm.setDataSource(out.getPath());
        long dur = Long.parseLong(String.valueOf(mm.extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION)));
        r.put("durationMs", dur).put("hasVideo", "yes".equals(mm.extractMetadata(MediaMetadataRetriever.METADATA_KEY_HAS_VIDEO)))
         .put("hasAudio", "yes".equals(mm.extractMetadata(MediaMetadataRetriever.METADATA_KEY_HAS_AUDIO)))
         .put("size", mm.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH) + "x" + mm.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT))
         .put("frameCount", mm.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_FRAME_COUNT));
        Bitmap fr = mm.getFrameAtTime(1_500_000); r.put("frameDecoded", fr != null); mm.release();
        // 播放器放一秒，看进度走没走
        MediaPlayer mp = new MediaPlayer(); mp.setDataSource(out.getPath()); mp.setVolume(0, 0); mp.prepare(); mp.start(); Thread.sleep(1200);
        int pos = mp.getCurrentPosition(); mp.release(); r.put("playedMs", pos);
        out.delete();
        boolean good = r.getBoolean("hasVideo") && r.getBoolean("hasAudio") && dur > 2000 && dur < 4500 && r.getBoolean("frameDecoded") && pos > 600;
        return r.put("ok", good ? "ok" : r.getBoolean("hasVideo") ? "warn" : "fail");
    }

    // ---------- UDP：直接发 DNS 查询（游戏、语音通话、QUIC 都走 UDP）----------
    JSONObject udp() throws Exception {
        JSONObject r = o(); int good = 0;
        byte[] qy = {0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0, 0, 1, 0, 1};
        for (String srv : new String[]{"8.8.8.8", "1.1.1.1", "9.9.9.9"}) {
            try (DatagramSocket ds = new DatagramSocket()) {
                ds.setSoTimeout(3000);
                long t = SystemClock.elapsedRealtime();
                ds.send(new DatagramPacket(qy, qy.length, InetAddress.getByName(srv), 53));
                DatagramPacket p = new DatagramPacket(new byte[512], 512); ds.receive(p);
                boolean ans = p.getLength() > 12 && p.getData()[0] == 0x12 && p.getData()[1] == 0x34 && ((p.getData()[7] & 255) > 0);
                r.put(srv, ans ? (SystemClock.elapsedRealtime() - t) + "ms" : "回包不对"); if (ans) good++;
            } catch (Exception e) { r.put(srv, e.getClass().getSimpleName()); }
        }
        return r.put("ok", good == 3 ? "ok" : good > 0 ? "warn" : "fail");
    }

    // ---------- 前台服务（音乐、导航、下载类 App 要用）----------
    JSONObject fgs() throws Exception {
        long t = SystemClock.elapsedRealtime();
        startForegroundService(new Intent(this, Fgs.class));
        boolean up = FGS.await(8, TimeUnit.SECONDS);
        JSONObject r = ok(up).put("latencyMs", SystemClock.elapsedRealtime() - t);
        Thread.sleep(11000); // 安卓 12 起前台服务通知最多推迟 10 秒才显示
        boolean shown = false; for (StatusBarNotification sb : getSystemService(NotificationManager.class).getActiveNotifications()) if (sb.getId() == 43) shown = true;
        stopService(new Intent(this, Fgs.class));
        return r.put("notificationShown", shown).put("ok", up && shown ? "ok" : up ? "warn" : "fail");
    }

    // ---------- 精确闹钟（闹钟、提醒类 App）----------
    JSONObject exactAlarm() throws Exception {
        AlarmManager am = getSystemService(AlarmManager.class);
        JSONObject r = o().put("canExact", am.canScheduleExactAlarms());
        if (!am.canScheduleExactAlarms()) return r.put("ok", "fail");
        final CountDownLatch l = new CountDownLatch(1);
        String act = "test.qphone.probe.EXACT";
        BroadcastReceiver br = new BroadcastReceiver() { public void onReceive(Context c, Intent i) { l.countDown(); } };
        registerReceiver(br, new IntentFilter(act), Context.RECEIVER_NOT_EXPORTED);
        PendingIntent pi = PendingIntent.getBroadcast(this, 2, new Intent(act).setPackage(getPackageName()), PendingIntent.FLAG_IMMUTABLE);
        long t = SystemClock.elapsedRealtime();
        // 系统规定闹钟最早 5 秒后响（AlarmManager 最小提前量），设 6 秒
        am.setExactAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, t + 6000, pi);
        boolean fired = l.await(20, TimeUnit.SECONDS); long late = SystemClock.elapsedRealtime() - t - 6000;
        unregisterReceiver(br);
        return r.put("fired", fired).put("lateMs", late).put("ok", fired && late < 1500 ? "ok" : fired ? "warn" : "fail");
    }

    // ---------- 通讯录：写一个联系人、读回来、删掉 ----------
    JSONObject contacts() throws Exception {
        ContentResolver cr = getContentResolver();
        ContentValues v = new ContentValues(); v.putNull(ContactsContract.RawContacts.ACCOUNT_TYPE); v.putNull(ContactsContract.RawContacts.ACCOUNT_NAME);
        Uri raw = cr.insert(ContactsContract.RawContacts.CONTENT_URI, v);
        long id = ContentUris.parseId(raw);
        ContentValues n = new ContentValues(); n.put(ContactsContract.Data.RAW_CONTACT_ID, id);
        n.put(ContactsContract.Data.MIMETYPE, ContactsContract.CommonDataKinds.Phone.CONTENT_ITEM_TYPE);
        n.put(ContactsContract.CommonDataKinds.Phone.NUMBER, "+85212345678"); cr.insert(ContactsContract.Data.CONTENT_URI, n);
        ContentValues nm = new ContentValues(); nm.put(ContactsContract.Data.RAW_CONTACT_ID, id);
        nm.put(ContactsContract.Data.MIMETYPE, ContactsContract.CommonDataKinds.StructuredName.CONTENT_ITEM_TYPE);
        nm.put(ContactsContract.CommonDataKinds.StructuredName.DISPLAY_NAME, "PPProbe Test"); cr.insert(ContactsContract.Data.CONTENT_URI, nm);
        boolean found = false;
        try (android.database.Cursor c = cr.query(ContactsContract.CommonDataKinds.Phone.CONTENT_URI, new String[]{ContactsContract.CommonDataKinds.Phone.NUMBER},
                ContactsContract.Data.RAW_CONTACT_ID + "=?", new String[]{String.valueOf(id)}, null)) { found = c != null && c.moveToFirst(); }
        int del = cr.delete(ContentUris.withAppendedId(ContactsContract.RawContacts.CONTENT_URI, id).buildUpon().appendQueryParameter(ContactsContract.CALLER_IS_SYNCADAPTER, "true").build(), null, null);
        return ok(found && del == 1).put("readBack", found).put("deleted", del);
    }

    // ---------- 账号 / 谷歌服务：登录谷歌账号要的组件在不在、能不能用 ----------
    JSONObject accountsGoogle() throws Exception {
        JSONObject r = o(); PackageManager pm = getPackageManager();
        JSONArray types = new JSONArray(); boolean googleAuth = false;
        for (android.accounts.AuthenticatorDescription d : android.accounts.AccountManager.get(this).getAuthenticatorTypes()) { types.put(d.type); if ("com.google".equals(d.type)) googleAuth = true; }
        r.put("authTypes", types).put("googleAuthenticator", googleAuth);
        boolean gms = false, vending = false, gsf = false;
        for (String[] x : new String[][]{{"com.google.android.gms", "gms"}, {"com.android.vending", "play"}, {"com.google.android.gsf", "gsf"}}) {
            try { ApplicationInfo ai = pm.getApplicationInfo(x[0], 0); r.put(x[1], ai.enabled ? "启用" : "停用"); if (ai.enabled) { if (x[1].equals("gms")) gms = true; if (x[1].equals("play")) vending = true; if (x[1].equals("gsf")) gsf = true; } }
            catch (PackageManager.NameNotFoundException e) { r.put(x[1], "没有"); }
        }
        boolean store = gms || vending;
        r.put("store", store);
        // 带商店的：组件齐全 + 谷歌账号登录入口在；不带商店的：本来就没有，算正常
        return r.put("ok", !store ? "ok" : gms && vending && gsf && googleAuth ? "ok" : "fail");
    }

    // ---------- 声音通道：有哪些输入输出设备、能不能拿到音频焦点 ----------
    JSONObject audioRouting() throws Exception {
        AudioManager am = getSystemService(AudioManager.class);
        JSONArray outs = new JSONArray(), ins = new JSONArray();
        for (AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)) outs.put(d.getType());
        for (AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_INPUTS)) ins.put(d.getType());
        AudioFocusRequest fr = new AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
                .setAudioAttributes(new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA).setContentType(AudioAttributes.CONTENT_TYPE_MUSIC).build())
                .setOnAudioFocusChangeListener(c -> { }, ui).build();
        int g = am.requestAudioFocus(fr); am.abandonAudioFocusRequest(fr);
        JSONObject r = o().put("outputs", outs).put("inputs", ins).put("focus", g == AudioManager.AUDIOFOCUS_REQUEST_GRANTED)
                .put("mode", am.getMode()).put("musicVol", am.getStreamVolume(AudioManager.STREAM_MUSIC)).put("musicMax", am.getStreamMaxVolume(AudioManager.STREAM_MUSIC))
                .put("ringerMode", am.getRingerMode()).put("sampleRate", am.getProperty(AudioManager.PROPERTY_OUTPUT_SAMPLE_RATE))
                .put("framesPerBuffer", am.getProperty(AudioManager.PROPERTY_OUTPUT_FRAMES_PER_BUFFER));
        boolean spk = false; for (int i = 0; i < outs.length(); i++) if (outs.getInt(i) == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER) spk = true;
        boolean mic = false; for (int i = 0; i < ins.length(); i++) if (ins.getInt(i) == AudioDeviceInfo.TYPE_BUILTIN_MIC) mic = true;
        r.put("speaker", spk).put("builtinMic", mic);
        return r.put("ok", spk && mic && g == AudioManager.AUDIOFOCUS_REQUEST_GRANTED ? "ok" : "warn");
    }

    // ---------- 电源：唤醒锁、省电白名单、温控 ----------
    JSONObject power() throws Exception {
        PowerManager pm = getSystemService(PowerManager.class);
        PowerManager.WakeLock wl = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "pp:probe"); wl.acquire(3000); boolean held = wl.isHeld(); wl.release();
        JSONObject r = o().put("wakeLock", held).put("interactive", pm.isInteractive()).put("idle", pm.isDeviceIdleMode())
                .put("ignoringBatteryOpt", pm.isIgnoringBatteryOptimizations(getPackageName())).put("thermalStatus", pm.getCurrentThermalStatus())
                .put("thermalHeadroom", Math.round(pm.getThermalHeadroom(10) * 100) / 100.0).put("sustainedPerf", pm.isSustainedPerformanceModeSupported());
        return r.put("ok", held && pm.getCurrentThermalStatus() < PowerManager.THERMAL_STATUS_SEVERE ? "ok" : "warn");
    }

    // ---------- 地区：时区、语言、SIM 国家、定位是不是同一个地方（天气、地图显示当地时间用）----------
    JSONObject region() throws Exception {
        JSONObject r = o();
        TelephonyManager tm = getSystemService(TelephonyManager.class);
        TimeZone tz = TimeZone.getDefault(); double offH = tz.getOffset(System.currentTimeMillis()) / 3_600_000.0;
        r.put("tz", tz.getID()).put("offsetH", offH).put("locale", Locale.getDefault().toLanguageTag())
         .put("simCountry", tm.getSimCountryIso()).put("netCountry", tm.getNetworkCountryIso());
        LocationManager lm = getSystemService(LocationManager.class);
        Location l = null; for (String p : new String[]{"fused", "gps", "network"}) { try { Location x = lm.getLastKnownLocation(p); if (x != null) { l = x; break; } } catch (Exception ignored) { } }
        if (l == null) return r.put("ok", "warn").put("location", "没有");
        r.put("lat", Math.round(l.getLatitude() * 100) / 100.0).put("lng", Math.round(l.getLongitude() * 100) / 100.0);
        double expect = l.getLongitude() / 15.0; // 经度推的时区，国家时区可能偏 2~3 小时（中国全用 +8）
        boolean tzOk = Math.abs(offH - expect) <= 3.5;
        String geoCountry = "";
        try { List<Address> a = new Geocoder(this, Locale.US).getFromLocation(l.getLatitude(), l.getLongitude(), 1); if (a != null && !a.isEmpty()) geoCountry = a.get(0).getCountryCode(); } catch (Exception e) { geoCountry = "geocoder:" + e.getClass().getSimpleName(); }
        r.put("geoCountry", geoCountry).put("tzMatchesLocation", tzOk);
        boolean simOk = tm.getSimCountryIso().isEmpty() || geoCountry.length() != 2 || geoCountry.equalsIgnoreCase(tm.getSimCountryIso());
        r.put("simMatchesLocation", simOk);
        return r.put("ok", tzOk && simOk ? "ok" : "warn");
    }
}
