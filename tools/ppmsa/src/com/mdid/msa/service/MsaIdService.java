package com.mdid.msa.service;

import android.app.Service;
import android.content.Intent;
import android.os.IBinder;

import repackage.com.bun.lib.MsaIdInterface;

// 取标识服务：App 里的 MSA SDK bind 这个服务，通过 AIDL 拿 OAID/VAID/AAID。
// OAID 是设备级标识（同一台机上所有 App 读到同一个），所以不区分调用方，直接返回本机的值。
// 证书校验（包名.cert）是 SDK 侧 App 自己做的事，和服务端无关，我们不管。
public class MsaIdService extends Service {

    private final MsaIdInterface.Stub binder = new MsaIdInterface.Stub() {
        @Override
        public boolean isSupported() {
            return true;
        }

        @Override
        public boolean isDataArrived() {
            return true;
        }

        @Override
        public String getOAID() {
            return Ids.get(MsaIdService.this, "oaid");
        }

        @Override
        public String getVAID() {
            return Ids.get(MsaIdService.this, "vaid");
        }

        @Override
        public String getAAID() {
            return Ids.get(MsaIdService.this, "aaid");
        }

        @Override
        public void shutDown() {
            // 无状态，不用关什么
        }
    };

    @Override
    public IBinder onBind(Intent intent) {
        return binder;
    }
}
