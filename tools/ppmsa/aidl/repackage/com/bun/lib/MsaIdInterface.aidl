// MsaIdInterface：移动安全联盟（MSA）统一补充设备标识服务的 binder 接口。
// 包名必须是 repackage.com.bun.lib —— 这是 MSA 官方 SDK/服务实际使用的（混淆后的）descriptor，
// App 里的 miit_mdid 官方 SDK 和开源 CN_OAID 都按这个名字连，名字对不上 enforceInterface 就抛异常。
// 方法顺序决定 binder transaction 码（isSupported=1 ... shutDown=6），必须和官方一致，别重排。
package repackage.com.bun.lib;

interface MsaIdInterface {
    boolean isSupported();
    boolean isDataArrived();
    String getOAID();
    String getVAID();
    String getAAID();
    void shutDown();
}
