package com.android.inputmethod.service;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.inputmethodservice.InputMethodService;
import android.os.Build;
import android.os.SystemClock;
import android.util.Base64;
import android.view.KeyEvent;
import android.view.View;
import android.view.inputmethod.InputConnection;
import android.widget.FrameLayout;

/**
 * 极简输入法：平时不弹可见软键盘，只负责把管家发来的文字/按键，通过输入法框架
 * 的 commitText / sendKeyEvent 提交进当前输入框——跟真人用手机软键盘打字走的是
 * 同一条路（editor-facing 的 InputConnection），比 adb `input text` 注入更真实。
 *
 * 管家发送方式（从 shell）：
 *   文字（中文用 base64，避开 am broadcast 的 utf-8 问题）：
 *     am broadcast -a com.android.inputmethod.service.TEXT --es b64 <base64(UTF-8)>
 *   纯 ASCII 也可直接 --es msg <text>
 *   按键（keycode，如删除 67 / 回车 66）：
 *     am broadcast -a com.android.inputmethod.service.KEY --ei code <keycode>
 */
public class PpIme extends InputMethodService {
    public static final String ACTION_TEXT = "com.android.inputmethod.service.TEXT";
    public static final String ACTION_KEY  = "com.android.inputmethod.service.KEY";

    private Recv receiver;

    @Override
    public void onCreate() {
        super.onCreate();
        receiver = new Recv(this);
        IntentFilter f = new IntentFilter();
        f.addAction(ACTION_TEXT);
        f.addAction(ACTION_KEY);
        // 安卓 13+ 动态注册的广播接收器必须声明导出与否；要收 shell 发来的广播需 EXPORTED。
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(receiver, f, Context.RECEIVER_EXPORTED);
        } else {
            registerReceiver(receiver, f);
        }
    }

    @Override
    public void onDestroy() {
        if (receiver != null) {
            try { unregisterReceiver(receiver); } catch (Exception e) { /* 已注销 */ }
            receiver = null;
        }
        super.onDestroy();
    }

    // 不显示可见软键盘（远程注入不需要屏幕键盘）：返回一个 0 尺寸视图。
    @Override
    public View onCreateInputView() {
        FrameLayout v = new FrameLayout(this);
        v.setMinimumHeight(0);
        return v;
    }

    @Override
    public boolean onEvaluateInputViewShown() {
        return false;
    }

    void handleText(String b64, String msg) {
        InputConnection ic = getCurrentInputConnection();
        if (ic == null) return;
        String text = null;
        if (b64 != null) {
            try {
                text = new String(Base64.decode(b64, Base64.DEFAULT), "UTF-8");
            } catch (Exception e) { /* 坏数据，忽略 */ }
        } else {
            text = msg;
        }
        if (text != null && text.length() > 0) {
            ic.commitText(text, 1);
        }
    }

    void handleKey(int code) {
        InputConnection ic = getCurrentInputConnection();
        if (ic == null || code <= 0) return;
        long now = SystemClock.uptimeMillis();
        ic.sendKeyEvent(new KeyEvent(now, now, KeyEvent.ACTION_DOWN, code, 0));
        ic.sendKeyEvent(new KeyEvent(now, now, KeyEvent.ACTION_UP, code, 0));
    }

    /** 命名静态内部类（不用匿名类，绕开 d8 对匿名类的 NPE bug）。 */
    static final class Recv extends BroadcastReceiver {
        private final PpIme ime;
        Recv(PpIme ime) { this.ime = ime; }

        @Override
        public void onReceive(Context ctx, Intent it) {
            final String action = it.getAction();
            if (ACTION_TEXT.equals(action)) {
                ime.handleText(it.getStringExtra("b64"), it.getStringExtra("msg"));
            } else if (ACTION_KEY.equals(action)) {
                ime.handleKey(it.getIntExtra("code", -1));
            }
        }
    }
}
