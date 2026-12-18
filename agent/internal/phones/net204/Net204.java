import java.net.*;
import javax.net.ssl.*;
public final class Net204 {
    static String probe(String host) {
        HttpsURLConnection c = null;
        try {
            c = (HttpsURLConnection) new URL("https://" + host + "/generate_204").openConnection();
            c.setUseCaches(false);
            c.setInstanceFollowRedirects(false);
            c.setConnectTimeout(3000);
            c.setReadTimeout(3000);
            return "http" + c.getResponseCode();
        } catch (UnknownHostException e) { return "dns"; }
          catch (SocketTimeoutException e) { return "timeout"; }
          catch (SSLException e) { return "tls"; }
          catch (SocketException e) { return "transport"; }
          catch (Exception e) { return "unknown"; }
        finally { if (c != null) c.disconnect(); }
    }
    private static final class Request extends Thread {
        final String host;
        volatile String result;
        volatile boolean started;
        Request(String host) { this.host = host; }
        public void run() { started = true; result = probe(host); }
        String outcome() {
            if (!started) return "unknown";
            String s = result;
            return s == null ? "timeout" : s;
        }
    }
    public static void main(String[] args) throws InterruptedException {
        Request a = new Request("www.google.com");
        Request b = new Request("cp.cloudflare.com");
        a.start();
        a.join(1200);
        if (!"http204".equals(a.result)) {
            b.start();
            long end = System.nanoTime() + 5000000000L;
            while (System.nanoTime() < end && (a.result == null || b.result == null)
                    && !"http204".equals(a.result) && !"http204".equals(b.result)) {
                Thread.sleep(50);
            }
        }
        System.out.println("PP204 " + a.outcome() + " " + (b.getState() == Thread.State.NEW ? "unused" : b.outcome()));
        System.out.flush();
        System.exit(0);
    }
}
