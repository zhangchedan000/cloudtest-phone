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
 if(getIntent().getBooleanExtra("graphicsOnly",false)){
  new Thread(()->{check("gpu",this::gl);say("DONE");runOnUiThread(this::finish);}).start();
  return;
 }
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
 static final int SIZE=128;
 static final int[][] COLORS={{43,96,177},{210,121,42},{83,157,64},{192,162,220}};

 static void requireGL(boolean ok){
  if(!ok)throw new IllegalStateException("EGL/GLES");
 }
 static ByteBuffer chart(boolean control){
  GLES20.glDisable(GLES20.GL_DITHER);
  GLES20.glEnable(GLES20.GL_SCISSOR_TEST);
  for(int i=0;i<4;i++){
   int[] rgb=COLORS[i];
   GLES20.glScissor((i%2)*64,(i/2)*64,64,64);
   GLES20.glClearColor(rgb[0]/255f,rgb[1]/255f,rgb[2]/255f,1);
   GLES20.glClear(GLES20.GL_COLOR_BUFFER_BIT);
  }
  if(control){
   GLES20.glScissor(18,31,1,1);
   GLES20.glClearColor(44/255f,96/255f,177/255f,1);
   GLES20.glClear(GLES20.GL_COLOR_BUFFER_BIT);
  }
  ByteBuffer pixels=ByteBuffer.allocateDirect(SIZE*SIZE*4);
  GLES20.glReadPixels(0,0,SIZE,SIZE,GLES20.GL_RGBA,GLES20.GL_UNSIGNED_BYTE,pixels);
  requireGL(GLES20.glGetError()==GLES20.GL_NO_ERROR);
  return pixels;
 }
 // This request is confined to this QA worker. The two samples use the
 // exact same draw calls as the baseline. Only the shim can change a byte.
 static JSONObject gridCheck(ByteBuffer baseline) throws Exception {
  final String option="Q1_GLES_GRID_V1";
  String previous=android.system.Os.getenv(option);
  requireGL(previous==null);
  ByteBuffer first,second;
  try{
   android.system.Os.setenv(option,android.os.Process.myPid()+":"+android.os.Process.myTid(),true);
   first=chart(false);
   second=chart(false);
  }finally{
   android.system.Os.unsetenv(option);
  }
  ByteBuffer after=chart(false);
  int detected=0,unexpected=0,repeat=0,residual=0;
  for(int i=0;i<SIZE*SIZE*4;i++){
   int x=(i/4)%SIZE,y=i/(SIZE*4);
   boolean marked=i%4==0 && x%8==4 && y%8==4;
   int delta=(baseline.get(i)^first.get(i))&255;
   if(delta!=0)detected++;
   if(delta!=(marked?1:0))unexpected++;
   if(second.get(i)!=first.get(i))repeat++;
   if(after.get(i)!=baseline.get(i))residual++;
  }
  return new JSONObject().put("detected",detected).put("unexpected",unexpected)
   .put("repeat",repeat).put("residual",residual);
 }
 void gl() throws Exception {
  EGLDisplay display=EGL14.eglGetDisplay(EGL14.EGL_DEFAULT_DISPLAY);
  int[] count=new int[2];
  requireGL(EGL14.eglInitialize(display,count,0,count,1));
  EGLContext ctx=EGL14.EGL_NO_CONTEXT;
  EGLSurface surface=EGL14.EGL_NO_SURFACE;
  try{
   EGLConfig[] config=new EGLConfig[1];
   int[] attrs={EGL14.EGL_SURFACE_TYPE,EGL14.EGL_PBUFFER_BIT,EGL14.EGL_RENDERABLE_TYPE,EGL14.EGL_OPENGL_ES2_BIT,
       EGL14.EGL_RED_SIZE,8,EGL14.EGL_GREEN_SIZE,8,EGL14.EGL_BLUE_SIZE,8,EGL14.EGL_ALPHA_SIZE,8,EGL14.EGL_NONE};
   requireGL(EGL14.eglChooseConfig(display,attrs,0,config,0,1,count,0) && count[0]>0);
   ctx=EGL14.eglCreateContext(display,config[0],EGL14.EGL_NO_CONTEXT,
       new int[]{EGL14.EGL_CONTEXT_CLIENT_VERSION,2,EGL14.EGL_NONE},0);
   requireGL(ctx!=EGL14.EGL_NO_CONTEXT);
   surface=EGL14.eglCreatePbufferSurface(display,config[0],
       new int[]{EGL14.EGL_WIDTH,SIZE,EGL14.EGL_HEIGHT,SIZE,EGL14.EGL_NONE},0);
   requireGL(surface!=EGL14.EGL_NO_SURFACE && EGL14.eglMakeCurrent(display,surface,surface,ctx));
   int[] limit=new int[1];
   GLES20.glGetIntegerv(GLES20.GL_MAX_TEXTURE_SIZE,limit,0);
   ByteBuffer a=chart(false),b=chart(false),c=chart(true);
   int different=0,errors=0,repeat=0,control=0;
   for(int i=0;i<SIZE*SIZE;i++){
    int x=i%SIZE,y=i/SIZE;
    int[] rgb=COLORS[x/64+2*(y/64)];
    int max=0;
    for(int channel=0;channel<4;channel++){
     int idx=i*4+channel;
     int value=a.get(idx)&255;
     int delta=Math.abs(value-(channel==3?255:rgb[channel]));
     max=Math.max(max,delta);
     if(a.get(idx)!=b.get(idx))repeat++;
     if(a.get(idx)!=c.get(idx)){
      if(x==18 && y==31 && channel==0 && Math.abs(value-(c.get(idx)&255))==1)control++;
      else errors++;
     }
    }
    if(max>0)different++;
    if(max>1)errors++;
   }
   JSONObject result=new JSONObject();
   result.put("renderer",GLES20.glGetString(GLES20.GL_RENDERER));
   result.put("version",GLES20.glGetString(GLES20.GL_VERSION));
   result.put("maxTexture",limit[0]);
   result.put("pixels",SIZE*SIZE);
   result.put("different",different);
   result.put("errors",errors);
   result.put("changed",repeat);
   result.put("control",control);
   requireGL(GLES20.glGetError()==GLES20.GL_NO_ERROR);
   try{result.put("driverGrid",gridCheck(a));}
   catch(Exception e){result.put("driverGrid",new JSONObject().put("error",e.getClass().getSimpleName()));}
   out("graphics",result);
  }finally{
   EGL14.eglMakeCurrent(display,EGL14.EGL_NO_SURFACE,EGL14.EGL_NO_SURFACE,EGL14.EGL_NO_CONTEXT);
   if(surface!=EGL14.EGL_NO_SURFACE)EGL14.eglDestroySurface(display,surface);
   if(ctx!=EGL14.EGL_NO_CONTEXT)EGL14.eglDestroyContext(display,ctx);
   EGL14.eglTerminate(display);
  }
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
