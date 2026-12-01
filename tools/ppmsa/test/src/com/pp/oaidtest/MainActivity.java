package com.pp.oaidtest;

import android.app.Activity;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.ServiceConnection;
import android.os.Build;
import android.os.Bundle;
import android.os.IBinder;
import android.util.Log;

import repackage.com.bun.lib.MsaIdInterface;

// OAID 测试读端：完全照 MSA SDK 的 MsaImpl 做法——先 start com.mdid.msa 的 MsaKlService，
// 再 bind MsaIdService，通过 AIDL MsaIdInterface.getOAID() 取值，写进 /sdcard/pp_oaid_test.txt + logcat。
// 用的 descriptor 是 repackage.com.bun.lib.MsaIdInterface，和真 App 的官方 SDK 一致——这端读到值 = 真 App 也能读到。
public class MainActivity extends Activity {
    static final String TAG = "PPOAIDTEST";
    static final String PKG = "com.mdid.msa";

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        try {
            Intent start = new Intent("com.bun.msa.action.start.service");
            start.setClassName(PKG, "com.mdid.msa.service.MsaKlService");
            start.putExtra("com.bun.msa.param.pkgname", getPackageName());
            if (Build.VERSION.SDK_INT >= 26) startForegroundService(start); else startService(start);
        } catch (Throwable t) {
            Log.e(TAG, "start MsaKlService 失败", t);
        }

        Intent bind = new Intent("com.bun.msa.action.bindto.service");
        bind.setClassName(PKG, "com.mdid.msa.service.MsaIdService");
        bind.putExtra("com.bun.msa.param.pkgname", getPackageName());
        boolean ok = bindService(bind, conn, Context.BIND_AUTO_CREATE);
        write("bindService 发起=" + ok);
    }

    private final ServiceConnection conn = new ServiceConnection() {
        @Override
        public void onServiceConnected(ComponentName name, IBinder service) {
            try {
                MsaIdInterface msa = MsaIdInterface.Stub.asInterface(service);
                String r = "OAID=" + msa.getOAID() + " VAID=" + msa.getVAID()
                        + " AAID=" + msa.getAAID() + " supported=" + msa.isSupported();
                write(r);
            } catch (Throwable t) {
                Log.e(TAG, "getOAID 失败", t);
                write("getOAID 异常：" + t);
            }
        }

        @Override
        public void onServiceDisconnected(ComponentName name) {}
    };

    private void write(String s) {
        Log.i(TAG, s); // 读结果：adb -s <ip>:5555 shell logcat -d -s PPOAIDTEST:I
    }
}
