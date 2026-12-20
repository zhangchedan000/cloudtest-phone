package test.qphone.chart;

import android.app.Activity;
import android.os.Bundle;
import android.opengl.*;
import android.util.Log;
import java.nio.ByteBuffer;
import org.json.JSONObject;

/** Independent SDK client. No permissions, native libraries or driver controls. */
public final class Chart extends Activity {
 @Override public void onCreate(Bundle state){
  super.onCreate(state);
  String token=getIntent().getStringExtra("k");
  if(token==null || !token.matches("[a-f0-9]{12,32}")){finish();return;}
  new Thread(()->{
   try{
    JSONObject first=measure();
    JSONObject next=measure();
    Log.i("Q1CHART",token+" "+new JSONObject().put("first",first).put("recreated",next));
   }catch(Throwable t){
    Log.e("Q1CHART",token+" ERROR "+t.getClass().getSimpleName());
   }finally{
    runOnUiThread(this::finish);
   }
  },"ChartWorker").start();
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
 static JSONObject measure() throws Exception {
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
   return result;
  }finally{
   EGL14.eglMakeCurrent(display,EGL14.EGL_NO_SURFACE,EGL14.EGL_NO_SURFACE,EGL14.EGL_NO_CONTEXT);
   if(surface!=EGL14.EGL_NO_SURFACE)EGL14.eglDestroySurface(display,surface);
   if(ctx!=EGL14.EGL_NO_CONTEXT)EGL14.eglDestroyContext(display,ctx);
   EGL14.eglTerminate(display);
  }
 }
}
