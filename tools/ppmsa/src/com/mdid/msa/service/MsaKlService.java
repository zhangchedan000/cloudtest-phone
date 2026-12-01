package com.mdid.msa.service;

import android.app.Service;
import android.content.Intent;
import android.os.IBinder;

// 唤醒服务：MSA SDK 取 OAID 前会先 start 这个服务（真机上用于触发标识初始化）。
// 我们的标识值早已由管家注入系统属性，这里什么都不用做，起来就自杀，省得占内存。
// targetSdk 25 下客户端的 startForegroundService 等同 startService，不要求 startForeground，不会崩。
public class MsaKlService extends Service {
    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        stopSelf();
        return START_NOT_STICKY;
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }
}
