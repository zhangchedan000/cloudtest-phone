"""Local browser QA for disposable Q1 instances. No external requests or grants."""
from contextlib import contextmanager, nullcontext
import threading
import hashlib
import json
import re
import secrets
import select as io_select
import subprocess
import sys
import time
import zlib

CHROME = "com.android.chrome"
WEB_PAGE = """<!doctype html><meta charset=utf-8>
<meta name=viewport content="width=device-width,initial-scale=1">
<title>Q1 graphics check</title>
<style>body{font:18px system-ui;background:#142734;color:white;margin:10vw 7vw}
canvas{width:39vw;image-rendering:pixelated}p{color:#91e6d2}</style>
<h1>WebGL 1 / 2</h1><p id=msg>Rendering…</p>
<script>
const msg=document.querySelector('#msg'), W=128, N=W*W;
const colors=[[43,96,177],[210,121,42],[83,157,64],[192,162,220]];
async function sample(kind){
 const canvas=document.createElement('canvas');
 canvas.width=canvas.height=W;document.body.append(canvas);
 const gl=canvas.getContext(kind,{antialias:false,preserveDrawingBuffer:true});
 if(!gl)throw Error('context');
 gl.disable(gl.DITHER);
 const result={pixels:N,errors:0,different:0,changed:0,control:0,maxTexture:gl.getParameter(gl.MAX_TEXTURE_SIZE)};
 const images=[];
 function read(){
   const a=new Uint8Array(N*4);
   gl.readPixels(0,0,W,W,gl.RGBA,gl.UNSIGNED_BYTE,a);
   if(gl.getError()!==gl.NO_ERROR || gl.isContextLost())throw Error('read');
   let url='';try{url=canvas.toDataURL('image/png')}catch(e){}
   images.push([a,url]);
   return a;
 }
 function chart(control,grid=false){
   gl.enable(gl.SCISSOR_TEST);
   colors.forEach(([r,g,b],i)=>{
     gl.scissor(i%2*64,Math.floor(i/2)*64,64,64);
     gl.clearColor(r/255,g/255,b/255,1);gl.clear(gl.COLOR_BUFFER_BIT);
   });
   if(control){
     gl.scissor(18,31,1,1);gl.clearColor(44/255,96/255,177/255,1);gl.clear(gl.COLOR_BUFFER_BIT);
   }
   if(grid){
     // Draw the local QA fixture into the framebuffer, never edit a readback.
     for(let y=4;y<W;y+=8)for(let x=4;x<W;x+=8){
       const [r,g,b]=colors[(x>>6)+2*(y>>6)];
       gl.scissor(x,y,1,1);
       gl.clearColor((r^1)/255,g/255,b/255,1);
       gl.clear(gl.COLOR_BUFFER_BIT);
     }
   }
   gl.disable(gl.SCISSOR_TEST);
   return read();
 }
 const first=chart(false),repeat=chart(false),control=chart(true);
 for(let i=0;i<N;i++){
   const rgb=colors[Number(i%W>=64)+2*Number(i>=W*64)];
   let max=0;
   for(let c=0;c<4;c++){
     const j=i*4+c;
     max=Math.max(max,Math.abs(first[j]-(c===3?255:rgb[c])));
     if(first[j]!==repeat[j])result.changed++;
     if(first[j]!==control[j]){
       if(i===31*W+18 && c===0 && Math.abs(first[j]-control[j])===1)result.control++;
       else result.errors++;
     }
   }
   if(max>0)result.different++;
   if(max>1)result.errors++;
 }
 const pageGrid={detected:0,unexpected:0,repeat:0,residual:0};
 const on=chart(false,true),again=chart(false,true),off=chart(false);
 for(let j=0;j<N*4;j++){
   const x=(j>>2)%W,y=Math.floor(j/(4*W));
   const expected=j%4===0 && x%8===4 && y%8===4 ? 1 : 0;
   const delta=first[j]^on[j];
   if(delta)pageGrid.detected++;
   if(delta!==expected)pageGrid.unexpected++;
   if(on[j]!==again[j])pageGrid.repeat++;
   if(first[j]!==off[j])pageGrid.residual++;
 }
 const p=gl.createProgram();
 function shader(type,src){
   const s=gl.createShader(type);gl.shaderSource(s,src);gl.compileShader(s);
   if(!gl.getShaderParameter(s,gl.COMPILE_STATUS)) throw Error('compile');
   gl.attachShader(p,s);
 }
 shader(gl.VERTEX_SHADER,'attribute vec2 pos;void main(){gl_Position=vec4(pos,0.,1.);}');
 shader(gl.FRAGMENT_SHADER,'precision highp float;void main(){vec2 uv=gl_FragCoord.xy/128.;gl_FragColor=vec4(uv,step(0.5,uv.x),1.);}');
 gl.linkProgram(p);if(!gl.getProgramParameter(p,gl.LINK_STATUS))throw Error('link');
 gl.useProgram(p);
 gl.bindBuffer(gl.ARRAY_BUFFER,gl.createBuffer());
 gl.bufferData(gl.ARRAY_BUFFER,new Float32Array([-1,-1,3,-1,-1,3]),gl.STATIC_DRAW);
 const loc=gl.getAttribLocation(p,'pos');gl.enableVertexAttribArray(loc);
 gl.vertexAttribPointer(loc,2,gl.FLOAT,false,0,0);
 function draw(){gl.drawArrays(gl.TRIANGLES,0,3);return read()}
 const a=draw(),b=draw();
 for(let i=0;i<N;i++){
   const x=i%W,y=Math.floor(i/W);
   const ref=[(x+.5)*255/W,(y+.5)*255/W,x>=64?255:0,255];
   for(let c=0;c<4;c++){
     if(Math.abs(a[i*4+c]-ref[c])>1.01)result.errors++;
     if(a[i*4+c]!==b[i*4+c])result.changed++;
   }
 }
 // Compare decoded RGBA, flipping the bottom-up GL rows once.
 const png={frames:0,mismatches:0};
 try{
   const target=document.createElement('canvas');
   target.width=target.height=W;
   const ctx=target.getContext('2d',{willReadFrequently:true});
   for(const [raw,url] of images){
     if(!url.startsWith('data:image/png;base64,'))throw Error('format');
     const image=new Image();image.src=url;await image.decode();
     if(image.naturalWidth!==W || image.naturalHeight!==W)throw Error('size');
     ctx.clearRect(0,0,W,W);ctx.drawImage(image,0,0);
     const decoded=ctx.getImageData(0,0,W,W).data;
     for(let y=0;y<W;y++)for(let k=0;k<W*4;k++){
       if(decoded[y*W*4+k]!==raw[(W-1-y)*W*4+k])png.mismatches++;
     }
     png.frames++;
   }
 }catch(e){png.error='decode'}
 // Query only after rendering. Missing or masked metadata cannot fail a pixel test.
 const context={};
 try{
   context.version=String(gl.getParameter(gl.VERSION)).slice(0,120);
   context.renderer=String(gl.getParameter(gl.RENDERER)).slice(0,120);
   const ext=gl.getExtension('WEBGL_debug_renderer_info');
   if(ext)context.details=String(gl.getParameter(ext.UNMASKED_RENDERER_WEBGL)).slice(0,200);
 }catch(e){}
 return {readback:result,png,pageGrid,context};
}
/*Q1_PRESENTATION*/
(async()=>{
 const data={};
 data.presentation=await presentationChecks();
 for(const kind of ['webgl','webgl2']){
   try{data[kind]=await sample(kind)}catch(e){data[kind]={error:'context or draw'}}
 }
 msg.textContent='Q1-WEB-__KEY__';
 await new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(done)));
 await fetch(location.pathname,{method:'POST',body:JSON.stringify(data)});
})();
</script>"""

# Only bind inside the phone's network namespace. One random URL, no static
# directory, no cookies, no remote endpoints. The helper has no API credentials.
WEB_SERVER = r"""
import http.server,sys,time
key=sys.argv[1]
body=sys.stdin.buffer.read()
class Handler(http.server.BaseHTTPRequestHandler):
 def log_message(self,*args):pass
 def do_GET(self):
  if self.path!='/'+key:return self.send_error(404)
  self.send_response(200)
  self.send_header('Content-Type','text/html; charset=utf-8')
  self.send_header('Cache-Control','no-store')
  self.send_header('Content-Length',str(len(body)))
  self.end_headers()
  self.wfile.write(body)
 def do_POST(self):
  n=int(self.headers.get('Content-Length','0'))
  if self.path!='/'+key or not 1<=n<=16384:return self.send_error(400)
  data=self.rfile.read(n)
  self.send_response(204);self.end_headers()
  print(data.hex(),flush=True)
class Local(http.server.HTTPServer):
 def get_request(self):
  client,addr=super().get_request();client.settimeout(4);return client,addr
srv=Local(('127.0.0.1',0),Handler)
print(srv.server_port,flush=True)
srv.timeout=2
until=time.monotonic()+170
while time.monotonic()<until:srv.handle_request()
"""


# A batch shares the gate across phones and both browser entry points.
_browser_slots = threading.BoundedSemaphore(2)


@contextmanager
def browser_slot(report, stress=False):
    queued = time.monotonic()
    with nullcontext() if stress else _browser_slots:
        report.update(queueSeconds=round(time.monotonic()-queued, 2),
                      scheduling='stress' if stress else 'paired')
        yield


def chrome_events(execute):
    # system_server is per Android instance, unlike the host kernel boot ID.
    raw = execute('sh', '-c', """echo "$(getprop sys.boot_completed) $(pidof system_server) $(awk '{print $22}' /proc/1/stat)"
logcat -b events -d -v epoch -s am_anr:V am_crash:V am_proc_died:V '*:S' 2>/dev/null && echo Q1_SCAN_OK""")
    rows = raw.strip().splitlines()
    if len(rows)<2 or not re.fullmatch(r'1 [1-9]\d* \d+', rows[0]) or rows[-1]!='Q1_SCAN_OK':
        raise RuntimeError('无法核对本轮开机和 Chrome 事件')
    events = set()
    for row in rows[1:-1]:
        match = re.match(r'^\s*(\d+\.\d+)\s+.*?\b(am_anr|am_crash|am_proc_died)\s*:\s*'
                         r'\[\s*\d+\s*,\s*(\d+)\s*,\s*com\.android\.chrome\s*[,\]]', row)
        if match:
            events.add(match.groups())
    return rows[0], events


@contextmanager
def watch_chrome(execute, report):
    boot, baseline = chrome_events(execute)
    try:
        yield
    finally:
        now, events = chrome_events(execute)
        if boot!=now:
            raise RuntimeError('验收期间系统重启，事件基线失效')
        faults = sorted(events-baseline)
        report['newEvents'] = [kind for _,kind,_ in faults]
        if faults:
            names = {'am_anr':'无响应','am_crash':'崩溃','am_proc_died':'主进程退出'}
            raise RuntimeError('Chrome 新增'+'、'.join(v for k,v in names.items() if k in report['newEvents']))


def await_draw(proc, report, started):
    # On a new profile first-run screens may block navigation. Only then fall
    # back to inspecting the UI. Leave the pipe intact for the payload check.
    ready = io_select.select([proc.stdout], [], [], 12)[0]
    report['firstReadTrigger'] = 'callback' if ready else 'timeout'
    if ready:
        report['callbackSeconds'] = round(time.monotonic()-started, 2)
        if proc.poll() is not None:
            raise RuntimeError('本地测试页提前退出')


def wait_chrome(execute, seconds=150, clock=time.monotonic, pause=time.sleep):
    """A package listing alone does not mean a launchable browser."""
    start = clock()
    consecutive = 0
    while clock()-start < seconds:
        installed = execute('pm','path',CHROME).startswith('package:')
        target = execute('cmd','package','resolve-activity','--brief','-a',
                         'android.intent.action.VIEW','-d','http://127.0.0.1/','-p',CHROME) if installed else ''
        consecutive = consecutive + 1 if any(
            x.startswith(CHROME+'/') for x in target.splitlines()) else 0
        if consecutive >= 2:
            return round(clock()-start,1)
        pause(2)
    raise RuntimeError('Chrome 安装或浏览器入口等待超时')


def check_window(focus):
    if re.search(r'App(?:lication)? Not Responding|\bANR[: ]',focus,re.I):
        raise RuntimeError('系统无响应窗口')
    return focus


def stable_ui(focus, read, attempts=3):
    """Only use a tree read entirely within one focused window."""
    for _ in range(attempts):
        before = check_window(focus())
        nodes = read()
        after = check_window(focus())
        if before == after and after and 'mCurrentFocus=null' not in after:
            return after, nodes
        time.sleep(.4)
    return '', []


def page_state(focus, elements, marker, previous, current):
    if not previous or current != previous:
        return '进程退出或变化'
    if not elements:
        return '页面未就绪'
    for node in elements:
        rid = str(node.get('resId') or node.get('resourceId') or node.get('id') or node.get('resource-id') or '')
        if ('permissioncontroller' in str(node.get('package','')) or
                re.search(r'permission_(allow|deny|rationale)|permission_dialog|modal_dialog|permission_prompt',rid)
                or rid.split('/')[-1] in ('alertTitle','parentPanel','buttonPanel','dialog_title')
                or (node.get('package') in ('com.android.systemui','android') and
                    ('dialog' in rid.lower() or 'alert' in rid.lower()))
                or (not node.get('class','').endswith('WebView') and
                    (not rid and not node.get('class') or node.get('class','').endswith('Button'))
                    and re.fullmatch(r'允许|允許|拒绝|拒絕|不允许|不允許|Allow|Block|Don.t allow|While using the app',
                                     str(node.get('text','')),re.I))):
            return '权限或对话框遮挡'
    if CHROME+'/' not in focus or 'ChromeTabbedActivity' not in focus:
        return '浏览器不在前台'
    if not any(n.get('package')==CHROME and marker in str(n.get('text','')) for n in elements):
        return '页面未就绪'
    return '通过'


def has_picture(header, compressed):
    # Android screencap emits non-interlaced RGB/RGBA8. A uniform frame has
    # exactly one possible filtered row for each filter and row position.
    w, h = (int.from_bytes(header[i:i+4], 'big') for i in (0,4))
    bpp = {2:3,6:4}.get(header[9]) if len(header)==13 else None
    if not bpp or header[8]!=8 or header[10:]!=bytes(3) or min(w,h)<2 or w*h>12000000:
        return False
    stride = w*bpp+1
    stream = zlib.decompressobj()
    try:
        raw = stream.decompress(compressed, stride*h+1)
    except zlib.error:
        return False
    if not stream.eof or stream.unused_data or len(raw)!=stride*h:
        return False
    pixel = raw[1:1+bpp]
    zero = bytes(bpp)
    half = bytes((x+1)//2 for x in pixel)
    full, sub = pixel*w, pixel+zero*(w-1)
    first = [full, sub, full, pixel+half*(w-1), sub]
    later = [full, sub, zero*w, half+zero*(w-1), zero*w]
    varied = False
    for i in range(0,len(raw),stride):
        if raw[i]>4:
            return False
        if not varied and raw[i+1:i+stride] != (later if i else first)[raw[i]]:
            varied = True
    return varied


def valid_png(data):
    if not data.startswith(b'\x89PNG\r\n\x1a\n') or len(data)>10000000:
        return False
    i=8
    chunks=[]
    image=bytearray()
    header=b""
    while i+12<=len(data):
        n=int.from_bytes(data[i:i+4],'big')
        if i+12+n>len(data):return False
        chunk=data[i+4:i+8+n]
        if zlib.crc32(chunk)!=int.from_bytes(data[i+8+n:i+12+n],'big'):return False
        if chunk[:4]==b'IHDR':
            if chunks or n!=13:return False
            header=chunk[4:]
        if chunk[:4]==b'IDAT':image.extend(chunk[4:])
        chunks.append(chunk[:4])
        i+=12+n
    return i==len(data) and chunks[:1]==[b'IHDR'] and b'IDAT' in chunks and chunks[-1]==b'IEND' and n==0 and chunks.count(b'IEND')==1 and has_picture(header,image)


def check_region(node, system_zone, observed='', expected=''):
    # Separate facts from different sources. Never infer region from UTC offset.
    result=dict(nodeRegion=node.get('country',''),nodeZone=node.get('timezone',''),
                systemZone=system_zone,observedRegion=observed,expectedRegion=expected)
    issues=[]
    if result['nodeZone'] and system_zone and result['nodeZone']!=system_zone:
        issues.append('节点与系统时区不同')
    if observed and result['nodeRegion'] and observed.upper()!=result['nodeRegion'].upper():
        issues.append('网页观测地区与节点登记不一致')
    if expected and (not observed or expected.upper()!=observed.upper()):
        issues.append('网页观测地区未达到测试要求')
    result['issues']=issues
    result['state']='review' if issues else ('verified' if observed and system_zone and result['nodeZone'] and result['nodeRegion'] else 'partial')
    return result


def chrome_intro(focus, nodes):
    return (CHROME+'/' in focus and bool(nodes) and
            all(x.get('package')==CHROME for x in nodes) and
            any(x.get('resId')=='notification_permission_rationale_title' for x in nodes))


def check_web_graphics(data, report, result, profile=None):
    """Retain both contexts even when one readback or export fails."""
    failures = []
    for key, label in [('webgl','WebGL 1'), ('webgl2','WebGL 2')]:
        entry = data.get(key) if type(data) is dict else None
        entry = entry if type(entry) is dict else {}
        raw, png = entry.get('readback'), entry.get('png')
        def metrics(value, names):
            if type(value) is not dict:
                return {}
            return {k:value[k] for k in names if type(value.get(k)) is int and 0<=value[k]<=2**31-1}
        pixels = metrics(raw, ('pixels','different','errors','changed','control','maxTexture'))
        exported = metrics(png, ('frames','mismatches'))
        read_ok = (len(pixels)==6 and pixels['pixels']==16384 and pixels['different']<=16384
                   and pixels['maxTexture']>=128 and pixels['errors']==pixels['changed']==0
                   and pixels['control']==1 and not raw.get('error') and not entry.get('error'))
        grid=metrics(entry.get('pageGrid'),('detected','unexpected','repeat','residual'))
        grid_ok=grid==dict(detected=256,unexpected=0,repeat=0,residual=0) and not entry.get('error')
        grid['state']='passed' if grid_ok else 'failed'
        if not grid_ok:
            failures.append(label+' 本地网页绘制对照')
        png_ok = (exported==dict(frames=8,mismatches=0) and not png.get('error') and not entry.get('error'))
        raw_context=entry.get('context')
        context={}
        if isinstance(raw_context,dict):
            for field in ('version','renderer','details'):
                s=raw_context.get(field)
                if isinstance(s,str) and s.strip():
                    context[field]=' '.join(s.split())[:200]
        report.setdefault('contexts', {})[key] = dict(readback=pixels,png=exported,pageGrid=grid,context=context,
            readState='passed' if read_ok else 'failed',pngState='passed' if png_ok else 'failed')
        if not read_ok:
            failures.append(label+' 绘制或像素回读')
        elif pixels['different']:
            result['warnings'].append(label+' 标准色块存在 1 级色差')
        if not png_ok:
            failures.append(label+' PNG 导出复核')
        declared = (((profile.get('gpu') or {}).get('glParams') or {}).get('MAX_TEXTURE_SIZE')
                    if profile is not None else (result.get('nativeGraphics') or {}).get('declaredMaxTexture'))
        if read_ok and type(declared) is int and declared>pixels['maxTexture']:
            result['warnings'].append(label+' 纹理上限低于档案声明')
    # Older clients show only the first context and overall status.
    report['webGL'] = report['contexts']['webgl']['readback']
    if failures:
        raise RuntimeError('、'.join(failures)+'未通过')


def web_qa(m, *, stress=False):
    report=m['result']['browser']={'state':'checking'}
    try:
        with browser_slot(report, stress):
            owned(m)
            def execute(*args):
                return agent(m,*args,timeout=16)
            def command(*args,**kwargs):
                return run('docker','exec','pp-'+m['id'],*args,**kwargs)
            if 'stream' in globals():
                # In the agent the trusted helpers precede this file.
                monitor,point,valid,complete=stream,checkpoint,healthy,matrix_ok
            else:
                from gpu_watch import stream as monitor,checkpoint as point,healthy as valid,matrix_ok as complete
            with monitor(m['id'],execute,clean) as live:
                phases=['local']
                def sample(phase):
                    owned(m)
                    point(report,phase,command,live)
                try:
                    try:
                        _web_qa(m, report)
                    except RuntimeError as exc:
                        if not report.get('notificationIntro') or not retry_local_page(report, str(exc), execute('pidof',CHROME)):
                            raise
                        # Fresh server and nonce, same Chrome lifetime and GPU monitor.
                        report['navigationRetry']=str(exc)
                        m['result']['warnings'].append('Chrome 引导后首次导航未完成，已重新采样')
                        _web_qa(m, report)
                    sample('local')
                    require(complete({'browser':report}),'WebGL 上下文组合验证失败')
                    if m.get('external_probe'):
                        phases.extend(['webgl','webgl2','canvas'])
                        m['external_probe'](m,report,execute,command,sample,globals())
                    else:
                        phases.append('finish')
                        sample('finish')
                    if report.get('gpuWatch',{}).get('unattributed'):
                        m['result']['warnings'].append('设备有未归属到 Chrome 的图形事件，已单独保留')
                    require(valid(report,phases),'GPU 日志、子进程或采样覆盖异常')
                finally:
                    if len(report.get('gpuWatch',{}).get('samples',[]))<len(phases):
                        sample('interrupted')
    except Exception as exc:
        report.update(state='failed',reason=err(exc))
        raise


def retry_local_page(report, reason, live):
    return bool(reason in ('页面未就绪','页面尚未稳定','页面渲染等待超时')
                and report.get('notificationIntro') and not report.get('navigationRetry')
                and report.get('newEvents')==[] and live and live==report.get('mainPid'))


def _web_qa(m, report):
    """Called only by the full test, on an owned disposable phone."""
    device_info=owned(m)
    meta=device_info.get('storeHealth') or {}
    if not meta.get('nodeZone'):
        node=next((x.get('check') or {} for x in api('/proxies') if x['id']==device_info.get('proxyId')), {})
        if node.get('ok'):meta=dict(nodeRegion=node.get('country',''),nodeZone=node.get('timezone',''))
    m['result']['region']=check_region(dict(country=meta.get('nodeRegion',''),timezone=meta.get('nodeZone','')),
        agent(m,'getprop','persist.sys.timezone'))
    m['result']['warnings'].extend(m['result']['region']['issues'])
    def execute(*args):
        return agent(m,*args,timeout=16)
    def focus():
        return execute('sh','-c','dumpsys window displays | grep mCurrentFocus | head -1')
    def ui():
        for attempt in range(3):
            owned(m)
            try:
                elements=api('/phones/'+m['id']+'/ui',timeout=20).get('elements',[])
                if elements:return elements
                raise OSError('empty UI')
            except (OSError,TimeoutError):
                report['readRetries']=report.get('readRetries',0)+1
                if attempt==2:raise RuntimeError('无法读取界面，未采信截图')
                time.sleep(1)
    def line(proc,seconds):
        if not io_select.select([proc.stdout],[],[],seconds)[0]:
            raise RuntimeError('页面渲染等待超时')
        return proc.stdout.readline().strip()
    report['readySeconds']=wait_chrome(execute)
    owned(m)
    device=run('docker','inspect','--format','{{.State.Pid}}','pp-'+m['id'])
    require(device.isdecimal() and int(device)>1,'测试容器未运行')
    nonce=secrets.token_hex(8)
    proc=subprocess.Popen(['nsenter','-t',device,'-n',sys.executable,'-I','-B','-c',WEB_SERVER,nonce],
            stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,env=clean)
    try:
        page=WEB_PAGE.replace('__KEY__',nonce)
        if '/*Q1_PRESENTATION*/' in page:
            page=page.replace('/*Q1_PRESENTATION*/',(root/'presentation.js').read_text())
        proc.stdin.write(page.encode())
        proc.stdin.close()
        port=line(proc,8).decode()
        require(port.isdecimal(),'本地测试页未启动')
        url='http://127.0.0.1:'+port+'/'+nonce
        with watch_chrome(execute,report):
            started=time.monotonic()
            execute('am','start','-W','-a','android.intent.action.VIEW','-d',url,'-p',CHROME)
            pid=execute('pidof',CHROME)
            require(pid.isdecimal(),'Chrome 主进程未启动')
            require(report.setdefault('mainPid',pid)==pid,'Chrome 主进程变化')
            await_draw(proc,report,started)
            marker=nonce  # exact per-run URL plus the canvas callback below
            last='页面未就绪'
            stable=0
            for attempt in range(16):
                if attempt:time.sleep(1.5)
                f,nodes=stable_ui(focus,ui)
                last=page_state(f,nodes,marker,pid,execute('pidof',CHROME))
                stable=stable+1 if last=='通过' else 0
                if stable>=2:break
                if last=='通过':continue
                if (last=='权限或对话框遮挡' and not report.get('notificationIntro') and
                        chrome_intro(f,nodes) and focus()==f):
                    owned(m)
                    execute('input','keyevent','KEYCODE_BACK')
                    report['notificationIntro']='已返回，未操作系统授权'
                    time.sleep(1)
                    require(execute('pidof',CHROME)==pid,'Chrome 主进程变化')
                    execute('am','start','-W','-a','android.intent.action.VIEW','-d',url,'-p',CHROME)
                    continue
                if last in ('进程退出或变化','权限或对话框遮挡'):raise RuntimeError(last)
                # Only decline optional Chrome sign-in in the first-run activity.
                if 'FirstRun' in f and CHROME+'/' in f:
                    button=next((n for n in nodes if n.get('package')==CHROME and n.get('clickable') and
                          n.get('text') in ('Stay signed out','保持登出狀態','No thanks','不用了，謝謝','不了，谢谢','不登录')),None)
                    if button and focus()==f:
                        owned(m)
                        x,y,u,v=button['bounds']
                        execute('input','tap',str((x+u)//2),str((y+v)//2))
                if attempt in (4,8) and 'ChromeTabbedActivity' in f and last=='页面未就绪':
                    execute('am','start','-W','-a','android.intent.action.VIEW','-d',url,'-p',CHROME)
            require(stable>=2,last if last!='通过' else '页面尚未稳定')
            data=json.loads(bytes.fromhex(line(proc,10).decode()))
            report['presentation']=data.get('presentation',[])
            check_web_graphics(data,report,m['result'],m.get('graphicsProfile'))
            for capture in range(2):
                owned(m)
                shot=subprocess.run(['/opt/prism-phone/prism-phone-agent','pp-cmdc',
                    str(root.parent/'phones'/m['id']/'ppc/s'),'--','screencap','-p'],
                    env=clean,capture_output=True,timeout=20)
                require(shot.returncode==0 and valid_png(shot.stdout),'截图损坏或缺失')
                f,nodes=stable_ui(focus,ui)
                state=page_state(f,nodes,marker,pid,execute('pidof',CHROME))
                if (state=='权限或对话框遮挡' and capture==0 and not report.get('notificationIntro')
                        and chrome_intro(f,nodes) and focus()==f):
                    owned(m)
                    execute('input','keyevent','KEYCODE_BACK')
                    report['notificationIntro']='截图时出现介绍页，丢弃截图并复核'
                    time.sleep(2)
                    require(page_state(*stable_ui(focus,ui),marker,pid,execute('pidof',CHROME))=='通过','遮挡未解除')
                    continue
                break
            require(state=='通过',state)
        target=out/(m['name']+m.get('chartSuffix','')+'-web.png')
        target.write_bytes(shot.stdout)
        report.update(state='passed',screenshot=target.name,sha256=hashlib.sha256(shot.stdout).hexdigest())
    finally:
        if proc.poll() is None:proc.terminate()
        proc.wait(timeout=5)
        proc.stdout.close()
