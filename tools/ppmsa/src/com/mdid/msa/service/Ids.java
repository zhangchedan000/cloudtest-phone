package com.mdid.msa.service;

import android.content.Context;
import android.provider.Settings;

import java.lang.reflect.Method;
import java.util.UUID;

// 标识值来源：优先读管家按机注入的系统属性 ro.pp.oaid / ro.pp.vaid / ro.pp.aaid；
// 读不到就从 ANDROID_ID 派生一个稳定 UUID 兜底，保证永不为空、每机唯一、重启不变（空 OAID 本身就是破绽）。
final class Ids {
    private Ids() {}

    static String get(Context ctx, String which) {
        String v = prop("ro.pp." + which);
        if (v != null && v.length() > 0) {
            return v;
        }
        return derive(ctx, which);
    }

    // 读系统属性（android.os.SystemProperties 是 @hide，用反射，省得对隐藏 API 编译）
    private static String prop(String key) {
        try {
            Class<?> c = Class.forName("android.os.SystemProperties");
            Method m = c.getMethod("get", String.class);
            Object r = m.invoke(null, key);
            return r == null ? "" : (String) r;
        } catch (Throwable t) {
            return "";
        }
    }

    // 从 ANDROID_ID 派生确定性 UUID（OAID 行业惯例就是 UUID 字符串形态）
    private static String derive(Context ctx, String which) {
        String aid = "";
        try {
            aid = Settings.Secure.getString(ctx.getContentResolver(), Settings.Secure.ANDROID_ID);
        } catch (Throwable t) {
            // ignore
        }
        if (aid == null) {
            aid = "";
        }
        byte[] seed = ("pp-" + which + "-" + aid).getBytes();
        return UUID.nameUUIDFromBytes(seed).toString();
    }
}
