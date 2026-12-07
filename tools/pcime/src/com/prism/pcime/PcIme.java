package com.prism.pcime;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.graphics.Color;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.StateListDrawable;
import android.inputmethodservice.InputMethodService;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.text.InputType;
import android.util.Base64;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.KeyEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.ExtractedText;
import android.view.inputmethod.ExtractedTextRequest;
import android.view.inputmethod.InputConnection;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.nio.charset.StandardCharsets;

/**
 * 云手机键盘：手机自己的输入法（源码说明见 AndroidManifest.xml）。
 *
 * 管家发来的广播（action {@link #ACTION}，只收持有 INJECT_EVENTS 的发送方）：
 *   --es t <base64(UTF-8 文字)>  把文字交给当前输入框（commitText，和手机键盘打出来的一样）
 *   --es k <按键名>              delete / forward_delete / enter / tab / up / down / left / right / move_home / move_end /
 *                                page_up / page_down / select_all / copy / cut / paste / undo / redo
 * 结果码：1 = 交给了输入框；2 = 现在没有输入框（没点中能打字的地方）；3 = 不认识的按键。
 */
public class PcIme extends InputMethodService {
    static final String ACTION = "com.prism.pcime.INPUT";
    static final String SENDER_PERMISSION = "android.permission.INJECT_EVENTS";
    static final int RESULT_OK = 1, RESULT_NO_FIELD = 2, RESULT_BAD_KEY = 3;

    private BroadcastReceiver receiver;
    private boolean shift;
    private boolean symbols;
    private LinearLayout keyboard;

    @Override
    public void onCreate() {
        super.onCreate();
        receiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                setResultCode(handle(intent));
            }
        };
        IntentFilter filter = new IntentFilter(ACTION);
        // 安卓 13+：别的进程（shell）发来的广播要 RECEIVER_EXPORTED；发送方必须有 INJECT_EVENTS（系统签名权限）
        registerReceiver(receiver, filter, SENDER_PERMISSION, new Handler(Looper.getMainLooper()), Context.RECEIVER_EXPORTED);
    }

    @Override
    public void onDestroy() {
        if (receiver != null) unregisterReceiver(receiver);
        super.onDestroy();
    }

    @Override
    public boolean onEvaluateFullscreenMode() {
        return false; // 横屏也不要全屏编辑框，和常见手机键盘一样
    }

    // ---------------- 管家发来的输入 ----------------

    private int handle(Intent intent) {
        InputConnection ic = getCurrentInputConnection();
        if (ic == null) return RESULT_NO_FIELD;
        String t = intent.getStringExtra("t");
        if (t != null) {
            String text = new String(Base64.decode(t, Base64.DEFAULT), StandardCharsets.UTF_8);
            if (!text.isEmpty()) {
                // 换行单独当回车处理（多行框换行、单行框触发「发送 / 搜索」），其余原样交给输入框
                String[] parts = text.split("\n", -1);
                for (int i = 0; i < parts.length; i++) {
                    if (i > 0) enter(ic);
                    if (!parts[i].isEmpty()) ic.commitText(parts[i], 1);
                }
            }
            return RESULT_OK;
        }
        String k = intent.getStringExtra("k");
        return k != null && key(ic, k) ? RESULT_OK : RESULT_BAD_KEY;
    }

    private boolean key(InputConnection ic, String k) {
        switch (k) {
            // 删除、左右移光标、行首行尾直接改输入框（同步完成），不发按键事件：按键事件是异步排队的，
            // 和紧接着打的字会乱序（实测「左移再打 X」变成 X 打在了最后）。
            case "delete": deleteChars(ic, -1); return true;
            case "forward_delete": deleteChars(ic, 1); return true;
            case "enter": enter(ic); return true;
            case "tab": sendDownUpKeyEvents(KeyEvent.KEYCODE_TAB); return true;
            case "up": sendDownUpKeyEvents(KeyEvent.KEYCODE_DPAD_UP); return true;
            case "down": sendDownUpKeyEvents(KeyEvent.KEYCODE_DPAD_DOWN); return true;
            case "left": moveCursor(ic, -1); return true;
            case "right": moveCursor(ic, 1); return true;
            case "move_home": moveCursor(ic, Integer.MIN_VALUE); return true;
            case "move_end": moveCursor(ic, Integer.MAX_VALUE); return true;
            case "page_up": sendDownUpKeyEvents(KeyEvent.KEYCODE_PAGE_UP); return true;
            case "page_down": sendDownUpKeyEvents(KeyEvent.KEYCODE_PAGE_DOWN); return true;
            case "select_all": { ic.performContextMenuAction(android.R.id.selectAll); return true; }
            case "copy": { ic.performContextMenuAction(android.R.id.copy); return true; }
            case "cut": { ic.performContextMenuAction(android.R.id.cut); return true; }
            case "paste": { ic.performContextMenuAction(android.R.id.paste); return true; }
            case "undo": ctrl(ic, KeyEvent.KEYCODE_Z); return true;
            case "redo": ctrl(ic, KeyEvent.KEYCODE_Y); return true;
            default: return false;
        }
    }


    /** 当前输入框的文字和光标（拿不到时为 null）。 */
    private ExtractedText extracted(InputConnection ic) {
        ExtractedText et = ic.getExtractedText(new ExtractedTextRequest(), 0);
        return et != null && et.text != null ? et : null;
    }

    /** 删一个字（dir -1 = 退格，1 = 向后删）；有选中的先删选中。按「字」删，不会把表情、生僻字切成两半。 */
    private void deleteChars(InputConnection ic, int dir) {
        CharSequence sel = ic.getSelectedText(0);
        if (sel != null && sel.length() > 0) {
            ic.commitText("", 1);
        } else if (dir < 0) {
            ic.deleteSurroundingTextInCodePoints(1, 0);
        } else {
            ic.deleteSurroundingTextInCodePoints(0, 1);
        }
    }

    /** 光标左右移一个字；MIN / MAX = 到开头 / 结尾。拿不到文字时退回发方向键。 */
    private void moveCursor(InputConnection ic, int delta) {
        ExtractedText et = extracted(ic);
        if (et == null) {
            int code = delta == Integer.MIN_VALUE ? KeyEvent.KEYCODE_MOVE_HOME : delta == Integer.MAX_VALUE ? KeyEvent.KEYCODE_MOVE_END
                    : delta < 0 ? KeyEvent.KEYCODE_DPAD_LEFT : KeyEvent.KEYCODE_DPAD_RIGHT;
            sendDownUpKeyEvents(code);
            return;
        }
        String text = et.text.toString();
        int start = Math.min(et.selectionStart, et.selectionEnd), end = Math.max(et.selectionStart, et.selectionEnd);
        int pos;
        if (delta == Integer.MIN_VALUE) pos = 0;
        else if (delta == Integer.MAX_VALUE) pos = text.length();
        else if (start != end) pos = delta < 0 ? start : end; // 有选中：左键到选中开头、右键到结尾（和电脑一样）
        else if (delta < 0) pos = start > 0 ? text.offsetByCodePoints(start, -1) : 0;
        else pos = start < text.length() ? text.offsetByCodePoints(start, 1) : text.length();
        ic.setSelection(et.startOffset + pos, et.startOffset + pos);
    }

    /** 回车：单行框有「发送 / 搜索 / 下一项」这类动作就执行它，多行框或没有动作就换行（和常见手机键盘一样）。 */
    private void enter(InputConnection ic) {
        EditorInfo ei = getCurrentInputEditorInfo();
        if (ei != null) {
            int action = ei.imeOptions & EditorInfo.IME_MASK_ACTION;
            boolean multiLine = (ei.inputType & InputType.TYPE_TEXT_FLAG_MULTI_LINE) != 0;
            boolean noAction = (ei.imeOptions & EditorInfo.IME_FLAG_NO_ENTER_ACTION) != 0;
            if (!multiLine && !noAction && action != EditorInfo.IME_ACTION_NONE && action != EditorInfo.IME_ACTION_UNSPECIFIED) {
                ic.performEditorAction(action);
                return;
            }
        }
        sendDownUpKeyEvents(KeyEvent.KEYCODE_ENTER);
    }

    private void ctrl(InputConnection ic, int code) {
        long now = SystemClock.uptimeMillis();
        ic.sendKeyEvent(new KeyEvent(now, now, KeyEvent.ACTION_DOWN, code, 0, KeyEvent.META_CTRL_ON | KeyEvent.META_CTRL_LEFT_ON));
        ic.sendKeyEvent(new KeyEvent(now, now, KeyEvent.ACTION_UP, code, 0, KeyEvent.META_CTRL_ON | KeyEvent.META_CTRL_LEFT_ON));
    }

    // ---------------- 屏幕上的键盘 ----------------

    private static final String[][] LETTERS = {
            {"1", "2", "3", "4", "5", "6", "7", "8", "9", "0"},
            {"q", "w", "e", "r", "t", "y", "u", "i", "o", "p"},
            {"a", "s", "d", "f", "g", "h", "j", "k", "l"},
            {"⇧", "z", "x", "c", "v", "b", "n", "m", "⌫"},
            {"?123", ",", " ", ".", "⏎"},
    };
    private static final String[][] SYMBOLS = {
            {"1", "2", "3", "4", "5", "6", "7", "8", "9", "0"},
            {"@", "#", "$", "_", "&", "-", "+", "(", ")", "/"},
            {"*", "\"", "'", ":", ";", "!", "?", "%", "="},
            {"~", "<", ">", "[", "]", "{", "}", "\\", "⌫"},
            {"ABC", ",", " ", ".", "⏎"},
    };

    @Override
    public View onCreateInputView() {
        keyboard = new LinearLayout(this);
        keyboard.setOrientation(LinearLayout.VERTICAL);
        keyboard.setBackgroundColor(Color.rgb(232, 234, 237));
        int pad = dp(4);
        keyboard.setPadding(pad, pad, pad, pad * 2);
        buildKeys();
        return keyboard;
    }

    @Override
    public void onStartInputView(EditorInfo info, boolean restarting) {
        super.onStartInputView(info, restarting);
        int cls = info.inputType & InputType.TYPE_MASK_CLASS;
        boolean wantSymbols = cls == InputType.TYPE_CLASS_NUMBER || cls == InputType.TYPE_CLASS_PHONE;
        if (wantSymbols != symbols || shift) {
            symbols = wantSymbols;
            shift = false;
            buildKeys();
        }
    }

    private void buildKeys() {
        if (keyboard == null) return;
        keyboard.removeAllViews();
        for (String[] row : symbols ? SYMBOLS : LETTERS) {
            LinearLayout line = new LinearLayout(this);
            line.setOrientation(LinearLayout.HORIZONTAL);
            line.setGravity(Gravity.CENTER_HORIZONTAL);
            for (String label : row) line.addView(keyView(label), keyParams(label, row.length));
            keyboard.addView(line, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, dp(50)));
        }
    }

    private LinearLayout.LayoutParams keyParams(String label, int rowLen) {
        float weight = 1f;
        if (label.equals(" ")) weight = 4f;
        else if (label.equals("⇧") || label.equals("⌫") || label.equals("⏎") || label.equals("?123") || label.equals("ABC")) weight = 1.5f;
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.MATCH_PARENT, weight);
        int m = dp(3);
        lp.setMargins(m, m, m, m);
        if (rowLen == 9 && !symbols && label.equals("a")) lp.leftMargin += dp(14);
        if (rowLen == 9 && !symbols && label.equals("l")) lp.rightMargin += dp(14);
        return lp;
    }

    private View keyView(final String label) {
        TextView v = new TextView(this);
        boolean special = label.length() > 1 || label.equals("⇧") || label.equals("⌫") || label.equals("⏎");
        String shown = label.equals(" ") ? "" : (shift && label.length() == 1 && Character.isLetter(label.charAt(0)) ? label.toUpperCase() : label);
        v.setText(shown);
        v.setGravity(Gravity.CENTER);
        v.setTextColor(Color.rgb(32, 33, 36));
        v.setTextSize(TypedValue.COMPLEX_UNIT_SP, special ? 15 : 20);
        if (label.equals("⇧") && shift) v.setTextColor(Color.rgb(26, 115, 232));
        v.setBackground(keyBackground(special));
        v.setOnClickListener(x -> press(label));
        return v;
    }

    private StateListDrawable keyBackground(boolean special) {
        StateListDrawable s = new StateListDrawable();
        s.addState(new int[]{android.R.attr.state_pressed}, round(Color.rgb(200, 203, 208)));
        s.addState(new int[]{}, round(special ? Color.rgb(210, 213, 218) : Color.WHITE));
        return s;
    }

    private GradientDrawable round(int color) {
        GradientDrawable d = new GradientDrawable();
        d.setColor(color);
        d.setCornerRadius(dp(6));
        return d;
    }

    private void press(String label) {
        InputConnection ic = getCurrentInputConnection();
        if (ic == null) return;
        switch (label) {
            case "⇧": shift = !shift; buildKeys(); return;
            case "⌫": deleteChars(ic, -1); return;
            case "⏎": enter(ic); return;
            case "?123": symbols = true; shift = false; buildKeys(); return;
            case "ABC": symbols = false; buildKeys(); return;
            default:
                String text = shift ? label.toUpperCase() : label;
                ic.commitText(text, 1);
                if (shift) { shift = false; buildKeys(); }
        }
    }

    private int dp(int v) {
        return Math.round(v * getResources().getDisplayMetrics().density);
    }
}
