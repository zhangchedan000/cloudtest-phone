// 云手机声音转发小工具：在容器里用 app_process 运行（不装 App），把手机正在播放的声音录下来、编成 Opus，写到标准输出。
// 管家程序把标准输出原样转给管理页 / 客户端，在电脑上播放（2026-12-07 用户要求「手机的声音在电脑上放」）。
//
//   CLASSPATH=/data/local/tmp/pp-audio.dex app_process / Audio [opus|pcm] [码率]
//
// 做法和开源投屏工具 scrcpy（Apache 2.0）的音频转发一样：
//   - 录「Remote Submix」（AudioSource.REMOTE_SUBMIX）：安卓自带的虚拟声道，正在播放的声音都能从这里录到；
//     本项目的手机扬声器本来就是虚拟的（声音没地方出），录走了也不影响什么。
//   - 以 shell 身份（uid 2000，包名 com.android.shell）录：系统只给了 shell「录制系统声音」的权限（CAPTURE_AUDIO_OUTPUT）。
//   - app_process 起的进程没有 Context，安卓 12 起录音要带「是谁在录」（AttributionSource），用 FakeContext 冒充 shell 包。
//   - 安卓 11 以上才支持。本项目的手机都是 13～16。
//
// 输出格式（大端）：
//   头：4 字节 "PPA1"，1 字节编码（1 = Opus，2 = PCM s16le），4 字节采样率，1 字节声道数
//   每包：4 字节长度，8 字节时间戳（微秒），数据
// Opus 每包是一帧（20 ms 左右）；PCM 每包是一段原始采样。Opus 编不了（极少见）就自动退回 PCM。
//
// 麦克风模式（2026-12-07 用户要求「电脑麦克风说话进手机」）：
//   CLASSPATH=... app_process / Audio mic
// 从标准输入读电脑送来的声音（PCM s16le，48 kHz，单声道，原始字节流），塞进手机里「正在录音的 App」：
//   用安卓自带的「录音注入」（AudioPolicy 动态策略，MIX_TYPE_RECORDERS + ROUTE_FLAG_LOOP_BACK，安卓测试框架和车机用的那套）：
//   按「录音用途」（麦克风、语音识别、通话、摄像）匹配手机里的录音，改成从我们写入的声音读。
//   要 MODIFY_AUDIO_ROUTING 权限，shell 有。不用改镜像、不用重启手机；本进程一退出，系统自动撤掉策略，录音恢复原样。
//   这些接口是系统 API（不在公开 android.jar 里），全部用反射调。
//   CLASSPATH=... app_process / Audio mictest [秒]：诊断用，像普通 App 一样录麦克风几秒，打印每 0.5 秒的音量。
//   CLASSPATH=... app_process / Audio probe：诊断用，像普通 App 一样查：有哪些声音设备、放音 / 录音实际走哪个设备、
//   「正在录音 / 正在放音」列表里看得到什么（2026-12-07 用户要求核对「App 看到的是不是手机自己的扬声器和麦克风」）。
//
// 新版声卡驱动（host/audio/audio_hw.c，2026-12-07）：镜像里带了它的手机，扬声器 / 麦克风本身就接到两个本机通道
// （抽象 unix socket @pp-audio-out / @pp-audio-in），放音、录音都不用再绕「远程混音」，App 看到的始终是内置扬声器 / 内置麦克风。
// 小程序先连这两个通道，连不上（旧镜像）再退回上面的老办法。管家和管理页不用管是哪种。
// 编译：tools/audio/build.sh。

import android.content.AttributionSource;
import android.content.Context;
import android.content.ContextWrapper;
import android.content.pm.ApplicationInfo;
import android.media.AudioFormat;
import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.media.AudioAttributes;
import android.media.AudioManager;
import android.media.AudioRecord;
import android.media.AudioTrack;
import android.media.MediaCodec;
import android.media.MediaFormat;
import android.os.Looper;
import android.os.Process;

import java.io.BufferedOutputStream;
import java.io.DataOutputStream;
import java.io.DataInputStream;
import java.io.EOFException;
import java.io.FileDescriptor;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.nio.ByteBuffer;

public final class Audio {
    static final int SAMPLE_RATE = 48000;
    static final int CHANNELS = 2;
    static final int SOURCE_REMOTE_SUBMIX = 8; // MediaRecorder.AudioSource.REMOTE_SUBMIX
    static final int CODEC_OPUS = 1, CODEC_PCM = 2;
    static final String SHELL_PACKAGE = "com.android.shell";
    static final int SHELL_UID = 2000;
    // 一次读 20 ms 的 PCM（48000 × 2 声道 × 2 字节 / 50）
    static final int CHUNK = SAMPLE_RATE * CHANNELS * 2 / 50;

    static Object activityThread;
    static Class<?> activityThreadClass;

    public static void main(String[] args) {
        String codec = args.length > 0 ? args[0] : "opus";
        try {
            becomeShell();
            prepare();
            if ("mic".equals(codec)) mic();
            else if ("probe".equals(codec)) probe();
            else if ("mictest".equals(codec)) micTest(intArg(args, 1, 5));
            else if ("tone".equals(codec)) tone(intArg(args, 1, 5));
            else run(codec, intArg(args, 1, 64000));
        } catch (Throwable t) {
            System.err.println("error " + t);
            t.printStackTrace();
            System.exit(1);
        }
    }

    // 读第 i 个参数当整数；没给或不是数字就用默认值（以前直接解析，probe 后面多跟一个字会悄悄退出）。
    static int intArg(String[] args, int i, int def) {
        if (args.length <= i) return def;
        try {
            return Integer.parseInt(args[i].trim());
        } catch (NumberFormatException e) {
            System.err.println("参数「" + args[i] + "」不是数字，按默认 " + def + " 处理");
            return def;
        }
    }

    // 切成 shell 用户：「录制系统声音」的权限只给了 shell（和剪贴板小工具 Clip.java 一样）。
    static void becomeShell() {
        try {
            if (android.system.Os.getuid() != 0) return;
            android.system.Os.setgid(SHELL_UID);
            android.system.Os.setuid(SHELL_UID);
        } catch (Throwable t) {
            System.err.println("切 shell 用户失败，按 root 试：" + t);
        }
    }

    // 给 app_process 补一个「像 App 一样」的运行环境（照 scrcpy 的 Workarounds）：主线程 Looper、ActivityThread、
    // 包信息（com.android.shell）、Application。每一步失败都继续，能录就行。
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
        } catch (Throwable t) {
            System.err.println("准备 ActivityThread 失败：" + t);
        }
        try { // 安卓 12 起 getSystemContext 要用到 ConfigurationController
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
        } catch (Throwable t) {
            System.err.println("填包信息失败：" + t);
        }
        try {
            android.app.Application app = new android.app.Application();
            set(ContextWrapper.class, app, "mBase", FakeContext.get());
            set(activityThreadClass, activityThread, "mInitialApplication", app);
        } catch (Throwable t) {
            System.err.println("填 Application 失败：" + t);
        }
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
        } catch (Throwable t) {
            return null;
        }
    }

    static AudioRecord openRecord() {
        AudioFormat fmt = new AudioFormat.Builder()
                .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                .setSampleRate(SAMPLE_RATE)
                .setChannelMask(AudioFormat.CHANNEL_IN_STEREO)
                .build();
        int min = AudioRecord.getMinBufferSize(SAMPLE_RATE, AudioFormat.CHANNEL_IN_STEREO, AudioFormat.ENCODING_PCM_16BIT);
        AudioRecord.Builder b = new AudioRecord.Builder()
                .setAudioSource(SOURCE_REMOTE_SUBMIX)
                .setAudioFormat(fmt)
                .setBufferSizeInBytes(Math.max(min, CHUNK * 8));
        if (android.os.Build.VERSION.SDK_INT >= 31) b.setContext(FakeContext.get());
        AudioRecord r = b.build();
        if (r.getState() != AudioRecord.STATE_INITIALIZED) throw new IllegalStateException("录音没初始化成功");
        return r;
    }

    static MediaCodec openOpus(int bitRate) {
        try {
            MediaFormat f = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_OPUS, SAMPLE_RATE, CHANNELS);
            f.setInteger(MediaFormat.KEY_BIT_RATE, bitRate);
            MediaCodec c = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_AUDIO_OPUS);
            c.configure(f, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE);
            c.start();
            return c;
        } catch (Throwable t) {
            System.err.println("Opus 编码器打不开，改发原始 PCM：" + t);
            return null;
        }
    }

    // 连新版声卡驱动的通道；连不上（旧镜像、驱动没起来）返回 null。
    static LocalSocket halConnect(String name) {
        try {
            LocalSocket s = new LocalSocket();
            s.connect(new LocalSocketAddress(name, LocalSocketAddress.Namespace.ABSTRACT));
            return s;
        } catch (IOException e) {
            return null;
        }
    }

    static void run(String codecName, int bitRate) throws IOException {
        LocalSocket hal = halConnect("pp-audio-out");
        final DataInputStream halIn = hal != null ? new DataInputStream(hal.getInputStream()) : null;
        AudioRecord rec = hal == null ? openRecord() : null;
        MediaCodec enc = "pcm".equals(codecName) ? null : openOpus(bitRate);
        DataOutputStream out = new DataOutputStream(new BufferedOutputStream(new FileOutputStream(FileDescriptor.out), 1 << 14));
        out.writeBytes("PPA1");
        out.writeByte(enc != null ? CODEC_OPUS : CODEC_PCM);
        out.writeInt(SAMPLE_RATE);
        out.writeByte(CHANNELS);
        out.flush();
        if (rec != null) rec.startRecording();
        System.err.println("开始录：" + (enc != null ? "opus " + bitRate : "pcm") + (hal != null ? "（声卡驱动通道）" : "（远程混音）"));

        byte[] pcm = new byte[CHUNK];
        long frames = 0; // 已读的采样帧数（算时间戳）
        MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
        byte[] pkt = new byte[0];
        while (true) {
            int n;
            if (halIn != null) { // 驱动送来的就是 48k 立体声 PCM16；凑满 20 ms 再编码（没在放声音时这里会等着）
                halIn.readFully(pcm, 0, pcm.length);
                n = pcm.length;
            } else {
                n = rec.read(pcm, 0, pcm.length);
            }
            if (n < 0) throw new IOException("录音读失败：" + n);
            if (n == 0) continue;
            long pts = frames * 1_000_000L / SAMPLE_RATE;
            frames += n / (CHANNELS * 2);
            if (enc == null) {
                out.writeInt(n);
                out.writeLong(pts);
                out.write(pcm, 0, n);
                out.flush(); // 写不出去（管家那头断了）会抛异常，进程就退出
                continue;
            }
            int in = enc.dequeueInputBuffer(20_000);
            if (in >= 0) {
                ByteBuffer ib = enc.getInputBuffer(in);
                ib.clear();
                int len = Math.min(n, ib.remaining());
                ib.put(pcm, 0, len);
                enc.queueInputBuffer(in, 0, len, pts, 0);
            }
            boolean wrote = false;
            for (int o = enc.dequeueOutputBuffer(info, 0); o >= 0 || o == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED; o = enc.dequeueOutputBuffer(info, 0)) {
                if (o < 0) continue;
                if ((info.flags & MediaCodec.BUFFER_FLAG_CODEC_CONFIG) == 0 && info.size > 0) {
                    ByteBuffer ob = enc.getOutputBuffer(o);
                    ob.position(info.offset);
                    ob.limit(info.offset + info.size);
                    if (pkt.length < info.size) pkt = new byte[info.size];
                    ob.get(pkt, 0, info.size);
                    out.writeInt(info.size);
                    out.writeLong(info.presentationTimeUs);
                    out.write(pkt, 0, info.size);
                    wrote = true;
                }
                enc.releaseOutputBuffer(o, false);
            }
            if (wrote) out.flush();
        }
    }

    // 会被换成「电脑麦克风」的录音用途（MediaRecorder.AudioSource）：
    // DEFAULT 0、MIC 1、CAMCORDER 5、VOICE_RECOGNITION 6、VOICE_COMMUNICATION 7、UNPROCESSED 9、VOICE_PERFORMANCE 10
    static final int[] MIC_PRESETS = {0, 1, 5, 6, 7, 9, 10};
    static final int RULE_MATCH_ATTRIBUTE_CAPTURE_PRESET = 2; // AudioMixingRule
    static final int ROUTE_FLAG_LOOP_BACK = 2;                // AudioMix

    static void mic() throws Exception {
        LocalSocket hal = halConnect("pp-audio-in");
        if (hal != null) { // 新版声卡驱动：电脑的声音直接写给「内置麦克风」
            System.err.println("麦克风注入就绪（声卡驱动通道）");
            java.io.OutputStream o = hal.getOutputStream();
            java.io.InputStream in = new FileInputStream(FileDescriptor.in);
            byte[] b = new byte[CHUNK / 2];
            long total = 0;
            try {
                for (int n; (n = in.read(b)) >= 0; ) if (n > 0) { o.write(b, 0, n); total += n; }
                System.err.println("麦克风输入结束，共 " + total + " 字节");
            } catch (Throwable t) {
                System.err.println("麦克风通道出错（已送 " + total + " 字节）：" + t);
            } finally {
                System.exit(0);
            }
        }
        AudioFormat fmt = new AudioFormat.Builder()
                .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                .setSampleRate(SAMPLE_RATE)
                .setChannelMask(AudioFormat.CHANNEL_IN_STEREO) // 数值上和 CHANNEL_OUT_STEREO 一样，注入用的 AudioTrack 也能用
                .build();
        Class<?> ruleB = Class.forName("android.media.audiopolicy.AudioMixingRule$Builder");
        Object rb = ruleB.getConstructor().newInstance();
        Method addMixRule = ruleB.getMethod("addMixRule", int.class, Object.class);
        Method setPreset = AudioAttributes.Builder.class.getMethod("setCapturePreset", int.class);
        for (int p : MIC_PRESETS) {
            AudioAttributes.Builder ab = new AudioAttributes.Builder();
            setPreset.invoke(ab, p);
            try {
                addMixRule.invoke(rb, RULE_MATCH_ATTRIBUTE_CAPTURE_PRESET, ab.build());
            } catch (Throwable t) {
                System.err.println("录音用途 " + p + " 加不上：" + t.getCause());
            }
        }
        Object rule = ruleB.getMethod("build").invoke(rb);
        Class<?> mixC = Class.forName("android.media.audiopolicy.AudioMix");
        Class<?> mixB = Class.forName("android.media.audiopolicy.AudioMix$Builder");
        Object mb = mixB.getConstructor(rule.getClass()).newInstance(rule);
        mixB.getMethod("setFormat", AudioFormat.class).invoke(mb, fmt);
        mixB.getMethod("setRouteFlags", int.class).invoke(mb, ROUTE_FLAG_LOOP_BACK);
        Object mix = mixB.getMethod("build").invoke(mb);
        Class<?> polB = Class.forName("android.media.audiopolicy.AudioPolicy$Builder");
        Object pb = polB.getConstructor(Context.class).newInstance(FakeContext.get());
        polB.getMethod("addMix", mixC).invoke(pb, mix);
        polB.getMethod("setLooper", Looper.class).invoke(pb, Looper.getMainLooper());
        Object policy = polB.getMethod("build").invoke(pb);
        AudioManager am = (AudioManager) FakeContext.get().getSystemService(Context.AUDIO_SERVICE);
        Class<?> polC = Class.forName("android.media.audiopolicy.AudioPolicy");
        int res = (Integer) AudioManager.class.getMethod("registerAudioPolicy", polC).invoke(am, policy);
        if (res != 0) throw new IllegalStateException("注册录音注入策略失败：" + res);
        AudioTrack track = (AudioTrack) polC.getMethod("createAudioTrackSource", mixC).invoke(policy, mix);
        track.play();
        System.err.println("麦克风注入就绪");

        // 两个线程：读的一直读标准输入（电脑送来的声音），写的往系统里写（阻塞写，音质好）。
        // 手机里没有 App 在录音时，系统那头不取数据，写线程会卡在 write 上——所以读写分开：读线程照样读，
        // 最多攒 0.32 秒，再多就丢最旧的；标准输入一结束（管家关了这一路）就直接退出进程，系统自动撤掉策略。
        final java.util.concurrent.ArrayBlockingQueue<byte[]> q = new java.util.concurrent.ArrayBlockingQueue<>(16);
        Thread writer = new Thread(() -> {
            try {
                while (true) {
                    byte[] b = q.take();
                    track.write(b, 0, b.length);
                }
            } catch (InterruptedException ignored) {
            }
        });
        writer.setDaemon(true);
        writer.start();
        DataInputStream in = new DataInputStream(new FileInputStream(FileDescriptor.in));
        byte[] mono = new byte[CHUNK / 2]; // 20 ms
        try {
            while (true) {
                int n = in.read(mono, 0, mono.length);
                if (n < 0) break;
                if ((n & 1) == 1) { in.readFully(mono, n, 1); n++; } // 凑整一个采样
                byte[] stereo = new byte[n * 2];
                for (int i = 0, j = 0; i < n; i += 2, j += 4) {
                    stereo[j] = mono[i]; stereo[j + 1] = mono[i + 1];
                    stereo[j + 2] = mono[i]; stereo[j + 3] = mono[i + 1];
                }
                while (!q.offer(stereo)) q.poll(); // 满了丢最旧的
            }
        } catch (EOFException ignored) {
        } finally {
            try { AudioManager.class.getMethod("unregisterAudioPolicy", polC).invoke(am, policy); } catch (Throwable ignored) { }
            System.exit(0); // 写线程可能还卡在 write 上，直接退
        }
    }

    static String devName(android.media.AudioDeviceInfo d) {
        if (d == null) return "（查不到）";
        String t;
        switch (d.getType()) {
            case 1: t = "内置听筒"; break;
            case 2: t = "内置扬声器"; break;
            case 15: t = "内置麦克风"; break;
            case 18: t = "通话线路"; break;
            case 25: t = "虚拟声卡(远程混音)"; break;
            case 3: t = "有线耳机"; break;
            case 8: t = "蓝牙"; break;
            case 11: case 12: case 22: t = "USB"; break;
            default: t = "其他";
        }
        return t + "[类型" + d.getType() + " 名称=" + d.getProductName() + " 地址=" + d.getAddress() + "]";
    }

    static void probe() throws Exception {
        AudioManager am = (AudioManager) FakeContext.get().getSystemService(Context.AUDIO_SERVICE);
        for (android.media.AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)) System.out.println("设备列表-输出：" + devName(d));
        for (android.media.AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_INPUTS)) System.out.println("设备列表-输入：" + devName(d));
        // 像音乐 App 一样放 2 秒静音，看实际走哪个设备
        AudioFormat outFmt = new AudioFormat.Builder().setEncoding(AudioFormat.ENCODING_PCM_16BIT).setSampleRate(SAMPLE_RATE)
                .setChannelMask(AudioFormat.CHANNEL_OUT_STEREO).build();
        final AudioTrack t = new AudioTrack.Builder()
                .setAudioAttributes(new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA).setContentType(AudioAttributes.CONTENT_TYPE_MUSIC).build())
                .setAudioFormat(outFmt).setTransferMode(AudioTrack.MODE_STREAM).setBufferSizeInBytes(CHUNK * 4).build();
        t.play();
        Thread w = new Thread(() -> { // 按实时速度写 2 秒静音；不阻塞写，写不进也不卡
            byte[] z = new byte[CHUNK];
            for (int i = 0; i < 100; i++) {
                t.write(z, 0, z.length, AudioTrack.WRITE_NON_BLOCKING);
                try { Thread.sleep(20); } catch (InterruptedException e) { return; }
            }
        });
        w.setDaemon(true);
        w.start();
        // 像录音 App 一样录麦克风
        AudioFormat inFmt = new AudioFormat.Builder().setEncoding(AudioFormat.ENCODING_PCM_16BIT).setSampleRate(SAMPLE_RATE)
                .setChannelMask(AudioFormat.CHANNEL_IN_MONO).build();
        AudioRecord.Builder rb = new AudioRecord.Builder().setAudioSource(1).setAudioFormat(inFmt).setBufferSizeInBytes(CHUNK * 8);
        if (android.os.Build.VERSION.SDK_INT >= 31) rb.setContext(FakeContext.get());
        AudioRecord r = rb.build();
        r.startRecording();
        short[] buf = new short[SAMPLE_RATE / 2];
        int n = 0;
        for (int i = 0; i < 2; i++) n = r.read(buf, 0, buf.length);
        long sum = 0;
        for (int i = 0; i < n; i++) sum += (long) buf[i] * buf[i];
        System.out.println("放音实际走：" + devName(t.getRoutedDevice()));
        System.out.println("录音实际走：" + devName(r.getRoutedDevice()) + "，录到的音量 " + (n > 0 ? (int) Math.sqrt(sum / (double) n) : -1));
        for (android.media.AudioRecordingConfiguration c : am.getActiveRecordingConfigurations())
            System.out.println("正在录音列表：用途=" + c.getClientAudioSource() + " 设备=" + devName(c.getAudioDevice()) + " 被静音=" + c.isClientSilenced());
        for (android.media.AudioPlaybackConfiguration c : am.getActivePlaybackConfigurations())
            System.out.println("正在放音列表：用途=" + c.getAudioAttributes().getUsage() + " 设备=" + (android.os.Build.VERSION.SDK_INT >= 34 ? devName(c.getAudioDeviceInfo()) : "-"));
        r.stop();
        r.release();
        w.join(3000);
        t.stop();
        t.release();
        System.out.flush();
        System.exit(0); // 别让残留的系统线程拖着不退
    }

    // 测试用：像音乐 App 一样放 N 秒 440Hz 提示音（验证扬声器那一路真的有声音出去）
    static void tone(int seconds) throws Exception {
        AudioFormat fmt = new AudioFormat.Builder().setEncoding(AudioFormat.ENCODING_PCM_16BIT).setSampleRate(SAMPLE_RATE)
                .setChannelMask(AudioFormat.CHANNEL_OUT_STEREO).build();
        AudioTrack t = new AudioTrack.Builder()
                .setAudioAttributes(new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA).setContentType(AudioAttributes.CONTENT_TYPE_MUSIC).build())
                .setAudioFormat(fmt).setTransferMode(AudioTrack.MODE_STREAM).setBufferSizeInBytes(CHUNK * 4).build();
        t.play();
        short[] buf = new short[SAMPLE_RATE / 50 * 2];
        long k = 0;
        for (int c = 0; c < seconds * 50; c++) {
            for (int i = 0; i < buf.length; i += 2, k++) buf[i] = buf[i + 1] = (short) (8000 * Math.sin(2 * Math.PI * 440 * k / SAMPLE_RATE));
            t.write(buf, 0, buf.length); // 阻塞写，自然按实时速度
        }
        System.out.println("放音走：" + devName(t.getRoutedDevice()));
        t.stop();
        t.release();
        System.exit(0);
    }
    static void micTest(int seconds) {
        AudioFormat fmt = new AudioFormat.Builder()
                .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                .setSampleRate(SAMPLE_RATE)
                .setChannelMask(AudioFormat.CHANNEL_IN_MONO)
                .build();
        AudioRecord.Builder b = new AudioRecord.Builder().setAudioSource(1).setAudioFormat(fmt).setBufferSizeInBytes(CHUNK * 8);
        if (android.os.Build.VERSION.SDK_INT >= 31) b.setContext(FakeContext.get());
        AudioRecord r = b.build();
        r.startRecording();
        short[] buf = new short[SAMPLE_RATE / 2];
        for (int k = 0; k < seconds * 2; k++) {
            int n = r.read(buf, 0, buf.length);
            long sum = 0;
            for (int i = 0; i < n; i++) sum += (long) buf[i] * buf[i];
            System.out.println("音量 " + (n > 0 ? (int) Math.sqrt(sum / (double) n) : -1) + "（读到 " + n + "）");
        }
        r.stop();
        r.release();
    }

    // 冒充 shell 包的 Context：录音时系统据此判断「是谁在录」（照 scrcpy 的 FakeContext）。
    static final class FakeContext extends ContextWrapper {
        private static FakeContext instance;

        static synchronized FakeContext get() {
            if (instance == null) instance = new FakeContext(systemContext());
            return instance;
        }

        private FakeContext(Context base) {
            super(base);
        }

        @Override
        public String getPackageName() {
            return SHELL_PACKAGE;
        }

        @Override
        public String getOpPackageName() {
            return SHELL_PACKAGE;
        }

        @Override
        public AttributionSource getAttributionSource() {
            return new AttributionSource.Builder(Process.myUid()).setPackageName(SHELL_PACKAGE).build();
        }

        @Override
        public int getDeviceId() {
            return 0;
        }

        @Override
        public Context getApplicationContext() {
            return this;
        }
    }
}
