# build-ime-image.sh 把本方法块追加到 LatinIME.smali 末尾（类级方法，位置随意），
# 并在 onCreate 的 `invoke-super {p0} ...InputMethodService;->onCreate()V` 之后插一行：
#   invoke-static {p0}, Lcom/android/inputmethod/latin/LatinIME;->ppCmdInstall(Lcom/android/inputmethod/latin/LatinIME;)V
# 作用：开机时动态注册 SyncReceiver（RECEIVER_EXPORTED=0x2，不进 manifest）。只引用框架 API，各版本通用。
.method static ppCmdInstall(Lcom/android/inputmethod/latin/LatinIME;)V
    .locals 4

    new-instance v0, Lcom/android/inputmethod/latin/LatinIME$SyncReceiver;

    invoke-direct {v0, p0}, Lcom/android/inputmethod/latin/LatinIME$SyncReceiver;-><init>(Landroid/inputmethodservice/InputMethodService;)V

    new-instance v1, Landroid/content/IntentFilter;

    invoke-direct {v1}, Landroid/content/IntentFilter;-><init>()V

    const-string v2, "com.android.inputmethod.latin.SYNC"

    invoke-virtual {v1, v2}, Landroid/content/IntentFilter;->addAction(Ljava/lang/String;)V

    const-string v2, "com.android.inputmethod.latin.SYNCKEY"

    invoke-virtual {v1, v2}, Landroid/content/IntentFilter;->addAction(Ljava/lang/String;)V

    const/4 v2, 0x2

    invoke-virtual {p0, v0, v1, v2}, Landroid/inputmethodservice/InputMethodService;->registerReceiver(Landroid/content/BroadcastReceiver;Landroid/content/IntentFilter;I)Landroid/content/Intent;

    return-void
.end method
