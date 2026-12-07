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
// 编译：tools/audio/build.sh。

import android.content.AttributionSource;
import android.content.Context;
import android.content.ContextWrapper;
import android.content.pm.ApplicationInfo;
import android.media.AudioFormat;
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
        int bitRate = args.length > 1 ? Integer.parseInt(args[1]) : 64000;
        try {
            becomeShell();
            prepare();
            if ("mic".equals(codec)) mic();
            else if ("mictest".equals(codec)) micTest(args.length > 1 ? Integer.parseInt(args[1]) : 5);
            else run(codec, bitRate);
        } catch (Throwable t) {
            System.err.println("error " + t);
            t.printStackTrace();
            System.exit(1);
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

    static void run(String codecName, int bitRate) throws IOException {
        AudioRecord rec = openRecord();
        MediaCodec enc = "pcm".equals(codecName) ? null : openOpus(bitRate);
        DataOutputStream out = new DataOutputStream(new BufferedOutputStream(new FileOutputStream(FileDescriptor.out), 1 << 14));
        out.writeBytes("PPA1");
        out.writeByte(enc != null ? CODEC_OPUS : CODEC_PCM);
        out.writeInt(SAMPLE_RATE);
        out.writeByte(CHANNELS);
        out.flush();
        rec.startRecording();
        System.err.println("开始录：" + (enc != null ? "opus " + bitRate : "pcm"));

        byte[] pcm = new byte[CHUNK];
        long frames = 0; // 已读的采样帧数（算时间戳）
        MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
        byte[] pkt = new byte[0];
        while (true) {
            int n = rec.read(pcm, 0, pcm.length);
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

        DataInputStream in = new DataInputStream(new FileInputStream(FileDescriptor.in));
        byte[] mono = new byte[CHUNK / 2];
        byte[] stereo = new byte[CHUNK];
        try {
            while (true) {
                int n = in.read(mono, 0, mono.length);
                if (n < 0) break; // 管家那头关了：退出，系统自动撤掉策略
                if ((n & 1) == 1) { in.readFully(mono, n, 1); n++; } // 凑整一个采样
                for (int i = 0, j = 0; i < n; i += 2, j += 4) {
                    stereo[j] = mono[i]; stereo[j + 1] = mono[i + 1];
                    stereo[j + 2] = mono[i]; stereo[j + 3] = mono[i + 1];
                }
                track.write(stereo, 0, n * 2);
            }
        } catch (EOFException ignored) {
        } finally {
            try { AudioManager.class.getMethod("unregisterAudioPolicy", polC).invoke(am, policy); } catch (Throwable ignored) { }
        }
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
