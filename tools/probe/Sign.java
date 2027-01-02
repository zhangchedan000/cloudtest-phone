import com.android.apksig.ApkSigner;
import java.io.*;
import java.security.*;
import java.security.cert.X509Certificate;
import java.util.*;
// 用 apksig 给探针签名（v1+v2+v3）。用法：java -cp apksig.jar:. Sign 钥匙.p12 未签名.apk 输出.apk
public class Sign {
    public static void main(String[] a) throws Exception {
        KeyStore ks = KeyStore.getInstance("PKCS12");
        try (InputStream in = new FileInputStream(a[0])) { ks.load(in, "android".toCharArray()); }
        PrivateKey k = (PrivateKey) ks.getKey("probe", "android".toCharArray());
        X509Certificate c = (X509Certificate) ks.getCertificate("probe");
        ApkSigner.SignerConfig sc = new ApkSigner.SignerConfig.Builder("probe", k, Collections.singletonList(c)).build();
        new ApkSigner.Builder(Collections.singletonList(sc)).setInputApk(new File(a[1])).setOutputApk(new File(a[2])).setMinSdkVersion(29).build().sign();
    }
}
