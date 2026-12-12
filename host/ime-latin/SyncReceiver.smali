# 隐蔽喂字接收器：烤进原生 AOSP 键盘（com.android.inputmethod.latin）的 dex。
# build-ime-image.sh 把本文件原样（'#' 开头是 smali 合法注释）复制成
#   dec/smali/com/android/inputmethod/latin/LatinIME$SyncReceiver.smali
# 它是 LatinIME 的内部类，开机时由 LatinIME.onCreate→ppCmdInstall 动态 registerReceiver 注册
# （动态注册，不进 manifest、PackageManager 枚举组件看不到）。收到两种广播：
#   com.android.inputmethod.latin.SYNC     --es b64 <base64(utf8)> | --es msg <文本>  → commitText 提交文字
#   com.android.inputmethod.latin.SYNCKEY  --ei code <keycode>                        → sendKeyEvent 按键（down+up）
# 只引用安卓框架 API + LatinIME 类名，各安卓版本通用（不依赖 LatinIME 的具体实现/寄存器）。
.class Lcom/android/inputmethod/latin/LatinIME$SyncReceiver;
.super Landroid/content/BroadcastReceiver;
.source "LatinIME.java"


# instance fields
.field final mIms:Landroid/inputmethodservice/InputMethodService;


# direct methods
.method constructor <init>(Landroid/inputmethodservice/InputMethodService;)V
    .locals 0

    invoke-direct {p0}, Landroid/content/BroadcastReceiver;-><init>()V

    iput-object p1, p0, Lcom/android/inputmethod/latin/LatinIME$SyncReceiver;->mIms:Landroid/inputmethodservice/InputMethodService;

    return-void
.end method


# virtual methods
.method public onReceive(Landroid/content/Context;Landroid/content/Intent;)V
    .locals 6

    invoke-virtual {p2}, Landroid/content/Intent;->getAction()Ljava/lang/String;

    move-result-object v0

    if-eqz v0, :cond_done

    iget-object v1, p0, Lcom/android/inputmethod/latin/LatinIME$SyncReceiver;->mIms:Landroid/inputmethodservice/InputMethodService;

    invoke-virtual {v1}, Landroid/inputmethodservice/InputMethodService;->getCurrentInputConnection()Landroid/view/inputmethod/InputConnection;

    move-result-object v1

    if-eqz v1, :cond_done

    const-string v2, "com.android.inputmethod.latin.SYNCKEY"

    invoke-virtual {v2, v0}, Ljava/lang/String;->equals(Ljava/lang/Object;)Z

    move-result v2

    if-eqz v2, :cond_text

    const-string v2, "code"

    const/4 v3, -0x1

    invoke-virtual {p2, v2, v3}, Landroid/content/Intent;->getIntExtra(Ljava/lang/String;I)I

    move-result v2

    if-lez v2, :cond_done

    invoke-interface {v1}, Landroid/view/inputmethod/InputConnection;->finishComposingText()Z

    new-instance v3, Landroid/view/KeyEvent;

    const/4 v4, 0x0

    invoke-direct {v3, v4, v2}, Landroid/view/KeyEvent;-><init>(II)V

    invoke-interface {v1, v3}, Landroid/view/inputmethod/InputConnection;->sendKeyEvent(Landroid/view/KeyEvent;)Z

    new-instance v3, Landroid/view/KeyEvent;

    const/4 v4, 0x1

    invoke-direct {v3, v4, v2}, Landroid/view/KeyEvent;-><init>(II)V

    invoke-interface {v1, v3}, Landroid/view/inputmethod/InputConnection;->sendKeyEvent(Landroid/view/KeyEvent;)Z

    goto :cond_done

    :cond_text
    const-string v2, "b64"

    invoke-virtual {p2, v2}, Landroid/content/Intent;->getStringExtra(Ljava/lang/String;)Ljava/lang/String;

    move-result-object v2

    if-eqz v2, :cond_msg

    const/4 v3, 0x0

    invoke-static {v2, v3}, Landroid/util/Base64;->decode(Ljava/lang/String;I)[B

    move-result-object v3

    new-instance v4, Ljava/lang/String;

    const-string v5, "UTF-8"

    invoke-direct {v4, v3, v5}, Ljava/lang/String;-><init>([BLjava/lang/String;)V

    goto :cond_commit

    :cond_msg
    const-string v2, "msg"

    invoke-virtual {p2, v2}, Landroid/content/Intent;->getStringExtra(Ljava/lang/String;)Ljava/lang/String;

    move-result-object v4

    :cond_commit
    if-eqz v4, :cond_done

    # 先结束原生键盘自己的「组词区」再提交（2026-12-12 修丢字：不结束的话，键盘把刚上屏的字母标成组词区，
    # 下一个 commitText 会把组词区整段替换掉，"Ab12" 逐字喂成 "b12"）
    invoke-interface {v1}, Landroid/view/inputmethod/InputConnection;->finishComposingText()Z

    const/4 v2, 0x1

    invoke-interface {v1, v4, v2}, Landroid/view/inputmethod/InputConnection;->commitText(Ljava/lang/CharSequence;I)Z

    :cond_done
    return-void
.end method
