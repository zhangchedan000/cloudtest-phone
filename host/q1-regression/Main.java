package test.qphone.qa;
import android.bluetooth.*;import android.bluetooth.le.*;
import android.app.*;import android.os.*;import android.content.*;import android.hardware.*;
import android.hardware.camera2.*;import android.media.*;import android.opengl.*;import android.view.*;
import android.util.*;import java.util.*;import java.util.concurrent.*;import java.nio.*;
import javax.crypto.*;import android.security.keystore.*;import android.graphics.ImageFormat;
import org.json.*;
import java.util.*;
public class Main extends Activity implements SensorEventListener {
 Handler h;
 void out(String k,Object v){say("T "+k+"="+v);}
 interface Probe{void run()throws Exception;}
 void check(String k,Probe p){try{p.run();}catch(Throwable e){out(k,"ERR "+e.getClass().getSimpleName());}}
 String key; SensorManager sm;
 void say(String msg){Log.i("Q1SHORT",key+" "+msg);}
 public void onAccuracyChanged(Sensor s,int a){}
 public void onSensorChanged(SensorEvent e){if(e.sensor.getType()==1){sm.unregisterListener(this,e.sensor);say("ACC "+Float.isFinite(e.values[0]));return;}say("E "+e.sensor.getType()+" "+e.values[0]+" "+e.timestamp);}
 public void onCreate(Bundle b){
 super.onCreate(b);getWindow().addFlags(128);key=getIntent().getStringExtra("k");
 try{
 sm=getSystemService(SensorManager.class);
 JSONObject jo=new JSONObject();
 JSONArray missing=new JSONArray();
 for(String permission:new String[]{"CAMERA","RECORD_AUDIO","ACTIVITY_RECOGNITION","BLUETOOTH_CONNECT","BLUETOOTH_SCAN","BLUETOOTH_ADVERTISE"})
  if(checkSelfPermission("android.permission."+permission)!=0)missing.put(permission);
 jo.put("missing",missing);
 if(missing.length()>0){say("INFO "+jo);return;}
 JSONArray ts=new JSONArray();
 for(Sensor s:sm.getSensorList(-1))ts.put(s.getType()+(s.isWakeUpSensor()?"w":"n"));
 jo.put("sensors",ts);
 for(int t:new int[]{1,8,18,19})jo.put("sub"+t,sm.registerListener(this,sm.getDefaultSensor(t),SensorManager.SENSOR_DELAY_NORMAL));
 AudioManager au=getSystemService(AudioManager.class);JSONArray ms=new JSONArray(),ports=new JSONArray();
 for(MicrophoneInfo m:au.getMicrophones())ms.put(m.getType()+":"+m.getId()+":"+m.getLocation());
 for(AudioDeviceInfo d:au.getDevices(AudioManager.GET_DEVICES_INPUTS))ports.put(d.getType()+":"+d.getId());
 jo.put("mics",ms);jo.put("inputs",ports);
 CameraManager cm=getSystemService(CameraManager.class);
 jo.put("cameraCount",cm.getCameraIdList().length);
 JSONObject fs=new JSONObject();
 for(String n:"camera.any camera.concurrent microphone bluetooth_le sensor.light sensor.proximity sensor.gyroscope sensor.accelerometer sensor.stepdetector sensor.stepcounter sensor.hinge_angle sensor.barometer fingerprint biometrics.face".split(" "))fs.put(n,getPackageManager().hasSystemFeature("android.hardware."+n));
 jo.put("features",fs);
 say("INFO "+jo);
 h=new Handler(getMainLooper());for(int j=0;j<45;j++)h.postDelayed(()->{
 BatteryManager bm=getSystemService(BatteryManager.class);
 Intent i=registerReceiver(null,new IntentFilter(Intent.ACTION_BATTERY_CHANGED));
 say("B "+i.getIntExtra("level",-1)+" "+bm.getIntProperty(4)+" "+i.getIntExtra("voltage",-1)+" "+bm.getIntProperty(1));
 },j*2000L);
 h.postDelayed(()->new Thread(()->all()).start(),12500);
 }catch(Throwable e){say("ERR "+e.getClass().getName());}
 }

 void all(){
 check("gpu",()->gl());
 check("avc",()->codec("video/avc"));
 check("hevc",()->codec("video/hevc"));
 check("nfc",()->{android.nfc.NfcAdapter n=android.nfc.NfcAdapter.getDefaultAdapter(this);out("nfc",n==null?"absent":n.isEnabled()?"enabled":"disabled");});
  check("audio",()->{
    AudioManager a=getSystemService(AudioManager.class);
    out("mics",a.getMicrophones().size());
    int len=AudioRecord.getMinBufferSize(48000,16,2);
    AudioRecord r=new AudioRecord(1,48000,16,2,Math.max(9600,len));
    AudioTrack t=new AudioTrack(3,48000,12,2,Math.max(38400,AudioTrack.getMinBufferSize(48000,12,2)),1);
    try{
     t.play();r.startRecording();long then=SystemClock.elapsedRealtime();
     int w=t.write(new short[9600],0,9600);
     int read=r.read(new short[4800],0,4800);
     out("audioIO",w+","+read+","+t.getPlaybackHeadPosition()+","+(SystemClock.elapsedRealtime()-then));
     out("audioRoute",t.getRoutedDevice().getType()+","+r.getRoutedDevice().getType());
    } finally{r.release();t.release();}
  });
  check("bluetooth",()->{BluetoothAdapter a=getSystemService(BluetoothManager.class).getAdapter();out("ble",a!=null&&a.isEnabled()&&a.getBluetoothLeScanner()!=null&&a.getBluetoothLeAdvertiser()!=null);});

 check("camera",()->{CameraManager c=getSystemService(CameraManager.class);for(String id:c.getCameraIdList()){camera(c,id);Thread.sleep(200);}});
 say("DONE");
 }
 void gl(){
 EGLDisplay d=EGL14.eglGetDisplay(0);int[] a=new int[2];EGL14.eglInitialize(d,a,0,a,1);
 EGLConfig[] cfg=new EGLConfig[1];EGL14.eglChooseConfig(d,new int[]{12339,1,12352,4,12324,8,12344},0,cfg,0,1,a,0);
 EGLContext c=EGL14.eglCreateContext(d,cfg[0],EGL14.EGL_NO_CONTEXT,new int[]{12440,2,12344},0);
 EGLSurface s=EGL14.eglCreatePbufferSurface(d,cfg[0],new int[]{12375,16,12374,16,12344},0);
 EGL14.eglMakeCurrent(d,s,s,c);GLES20.glClearColor(1,0,0,1);GLES20.glClear(16384);
 ByteBuffer b=ByteBuffer.allocateDirect(4);GLES20.glReadPixels(0,0,1,1,6408,5121,b);
 out("gl",GLES20.glGetString(7937)+":"+(b.get(0)&255)+":"+GLES20.glGetError()); EGL14.eglMakeCurrent(d,EGL14.EGL_NO_SURFACE,EGL14.EGL_NO_SURFACE,EGL14.EGL_NO_CONTEXT);EGL14.eglDestroySurface(d,s);EGL14.eglDestroyContext(d,c);
 }
void codec(String type)throws Exception{
 int w=640,hg=480;MediaFormat f=MediaFormat.createVideoFormat(type,w,hg);
 f.setInteger("color-format",2130708361);f.setInteger("bitrate",1000000);f.setInteger("frame-rate",25);f.setInteger("i-frame-interval",1);
 MediaCodec e=MediaCodec.createEncoderByType(type);MediaCodec.BufferInfo info=new MediaCodec.BufferInfo();MediaFormat fmt=null;
 List<byte[]> data=new ArrayList<>();String en=e.getName();Surface sf=null;
 try{e.configure(f,null,null,1);sf=e.createInputSurface();e.start();
 for(int j=0;j<4;j++){android.graphics.Canvas cc=sf.lockCanvas(null);cc.drawColor(0xff336699+j);sf.unlockCanvasAndPost(cc);Thread.sleep(45);}
 e.signalEndOfInputStream();
 for(int j=0;j<26;j++){int r=e.dequeueOutputBuffer(info,120000);if(r==-2)fmt=e.getOutputFormat();if(r>=0){
 if(info.size>0&&(info.flags&2)==0){ByteBuffer b=e.getOutputBuffer(r);byte[] arr=new byte[info.size];b.get(arr);data.add(arr);}
 e.releaseOutputBuffer(r,false);if((info.flags&4)!=0)break;}}
 }finally{if(sf!=null)sf.release();e.release();}
 out(type+"enc",en+":"+data.size());if(data.size()==0||fmt==null)return;
 MediaCodec d=MediaCodec.createDecoderByType(type);int got=0;try{
 MediaFormat df=MediaFormat.createVideoFormat(type,w,hg);
 for(String k:new String[]{"csd-0","csd-1","csd-2"})if(fmt.containsKey(k))df.setByteBuffer(k,fmt.getByteBuffer(k));
 d.configure(df,null,null,0);d.start();
 for(int j=0;j<data.size();j++){int r=d.dequeueInputBuffer(500000);if(r<0)break;byte[] arr=data.get(j);d.getInputBuffer(r).put(arr);d.queueInputBuffer(r,0,arr.length,j*40000,j==data.size()-1?4:0);}
 for(int j=0;j<22;j++){int r=d.dequeueOutputBuffer(info,120000);if(r>=0){if(info.size>0)got++;d.releaseOutputBuffer(r,false);if((info.flags&4)!=0)break;}}
 out(type+"dec",d.getName()+":"+got);}finally{d.release();}
 }
 void camera(CameraManager c,String id)throws Exception{
 out("facing"+id,c.getCameraCharacteristics(id).get(CameraCharacteristics.LENS_FACING));
 Size[] sizes=c.getCameraCharacteristics(id).get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP).getOutputSizes(256);
 Size sz=sizes[0];for(Size x:sizes)if(x.getWidth()==640){sz=x;break;}
 ImageReader ir=ImageReader.newInstance(sz.getWidth(),sz.getHeight(),256,3);CountDownLatch latch=new CountDownLatch(1);
 final CameraDevice[] dev={null};final int[] frames={0};final String[] err={""};
 ir.setOnImageAvailableListener(q->{Image im=q.acquireLatestImage();if(im!=null){ByteBuffer y=im.getPlanes()[0].getBuffer();if(y.remaining()>256&&y.get(0)==(byte)255&&y.get(1)==(byte)216){frames[0]++;latch.countDown();}im.close();}},h);
 try{c.openCamera(id,new CameraDevice.StateCallback(){
 public void onOpened(CameraDevice d){dev[0]=d;try{d.createCaptureSession(Collections.singletonList(ir.getSurface()),new CameraCaptureSession.StateCallback(){
 public void onConfigured(CameraCaptureSession s){try{CaptureRequest.Builder b=d.createCaptureRequest(2);b.addTarget(ir.getSurface());s.capture(b.build(),new CameraCaptureSession.CaptureCallback(){public void onCaptureCompleted(CameraCaptureSession session,CaptureRequest request,TotalCaptureResult result){out("frame"+id,"AF="+result.get(CaptureResult.CONTROL_AF_STATE)+" flash="+result.get(CaptureResult.FLASH_STATE)+" exposure="+result.get(CaptureResult.SENSOR_EXPOSURE_TIME));}},h);}catch(Exception e){err[0]=e.toString();}}
 public void onConfigureFailed(CameraCaptureSession s){err[0]="config";}},h);}catch(Exception e){err[0]=e.toString();}}
 public void onDisconnected(CameraDevice d){d.close();}public void onError(CameraDevice d,int e){err[0]="err"+e;d.close();}},h);
 latch.await(5,TimeUnit.SECONDS);out("cam"+id,sz+":"+frames[0]+":"+err[0]);}finally{if(dev[0]!=null)dev[0].close();ir.close();}
 }
}
