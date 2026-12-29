"""Opt-in Q1 test only. No changes to Chrome or ANGLE settings."""
from types import SimpleNamespace
import copy
import hashlib
import io
import re
import subprocess
import time

from PIL import Image, ImageChops
APK = 'test.qphone.chart'
CHROME = 'com.android.chrome'
PKGS = (APK, CHROME)
PAGES = {
    'webgl': 'https://mdn.github.io/dom-examples/webgl-examples/tutorial/sample3/',
    'webgl2': 'https://webgl2fundamentals.org/webgl/webgl-fundamentals.html',
    'canvas': 'https://mdn.github.io/dom-examples/canvas/pixel-manipulation/color-picker.html',
}


def require(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def modules(command,package):
    # Retain only a set of graphics library names per process role.
    require(package in PKGS,'图形目标错误')
    code = r"""
for p in /proc/[0-9]*; do
  IFS= read -r n 2>/dev/null < "$p/comm" || continue
  case "$n" in test.qphone*|com.android.chr*|*chart*|*chrome*|*privileged*|*sandboxed*|*Gpu*|*GPU*|*process*|*ChildProcess*) ;; *) continue;; esac
  n=$(tr '\000' '\n' < "$p/cmdline" 2>/dev/null | head -1)
  case "$n" in "$1") role=main;; "$1":privileged_process*) role=privileged;; "$1":*) role=other;; *) continue;; esac
  echo "$role active"
  grep -E '/(libGLES|libEGL|vulkan[.]|libvulkan|libVk|libmali)' "$p/maps" 2>/dev/null |
    sed "s|.*/|$role |" | sort -u
done"""
    rows=command('sh','-c',code,'sh',package,timeout=16)
    result={}
    for line in rows.splitlines():
        if re.fullmatch(r'(main|privileged|other) (active|[a-zA-Z0-9._-]{1,64}\.so)',line):
            role,lib=line.split()
            result.setdefault(role,set()).add(lib)
    return {k:sorted(v) for k,v in result.items()}


def box(image,kind):
    """Locate the visible test figure from its geometry and colours, excluding browser UI."""
    w,h=image.size
    require(w>=320 and h>=480 and kind in PAGES,'外页尺寸异常')
    if kind=='webgl2':
        region=image.crop((w//4,h//10,w*19//20,h*4//5))
        red,green,blue=region.split()
        mask=ImageChops.multiply(red.point(lambda v:255 if v>243 else 0),
                                 green.point(lambda v:255 if v<13 else 0))
        mask=ImageChops.multiply(mask,blue.point(lambda v:255 if 115<v<141 else 0))
        bounds=mask.getbbox()
        if bounds:
            x,y,x2,y2=bounds
            area=(x2-x)*(y2-y)
            if (w*.18<x2-x<w*.41 and w*.10<y2-y<w*.30 and
                    .44*area < mask.histogram()[255] < .56*area):
                return x+w//4,y+h//10,x2+w//4,y2+h//10
        return None
    # The two MDN pages use the default mobile layout viewport with a fixed
    # canvas on the left. Find the longest coloured vertical run at its centre.
    if kind=='canvas':
        # White reflections in the water can interrupt a single column.
        x,ww=round(11*w/980),round(300*w/980)
        img=image.crop((x,0,x+ww,h*3//5)).resize((32,h*3//5)).convert('L')
        active=[y for y in range(h//18,img.height)
                if sum(img.getpixel((u,y))<236 for u in range(32))>=14]
        if not active:return None
        groups=[[active[0]]]
        for y in active[1:]:
            if y-groups[-1][-1]>max(2,round(w*.005)):groups.append([])
            groups[-1].append(y)
        g=max(groups,key=len)
        if not w*.20<g[-1]-g[0]+1<w*.25:return None
        rect=(x,g[0],x+ww,g[0]+round(227*w/980))
        if len(image.crop(rect).resize((32,32)).getcolors(1024))<300:return None
        return rect
    cx = int(w*.335)
    runs=[]
    start=None
    for y in range(h//18,h*4//5):
        c=image.getpixel((cx,y))
        good=max(c)<245 or max(c)-min(c)>18
        if good and start is None:
            start=y
        if not good and start is not None:
            runs.append((start,y))
            start=None
    height=w*480/980
    for top,bottom in sorted(runs,key=lambda b:abs(b[1]-b[0]-height)):
        dh=bottom-top
        if not .77*height<dh<1.19*height:
            continue
        width=round(dh*640/480)
        x=round(w*8/980)
        patch=image.crop((x,top,x+width,bottom))
        if kind=='webgl':
            if max(patch.getpixel((width//10,dh//8)))>15:
                continue
            if not all(max(patch.getpixel((int(width*u),int(dh*v))))>60 for u,v in [(.44,.42),(.56,.58)]):
                continue
        if len(patch.resize((32,32)).getcolors(1024))<55:
            continue
        return x,top,x+width,bottom
    return None


def shot(m, root, clean):
    p=subprocess.run(['/opt/prism-phone/prism-phone-agent','pp-cmdc',
          str(root.parent/'phones'/m['id']/'ppc/s'),'--','screencap','-p'],
          env=clean,capture_output=True,timeout=18,check=True)
    with Image.open(io.BytesIO(p.stdout)) as src:
        require(src.format=='PNG','截图无效')
        return src.convert('RGB')


def toolbar_hint(image):
    """Chrome's blue toolbar coach mark over the top of a sample."""
    im=image.resize((120,240),Image.Resampling.NEAREST)
    return sum(abs(r-73)+abs(g-93)+abs(b-146)<16
               for r,g,b in im.crop((16,12,120,66)).getdata())>540


def capture(m,kind,execute,ui,command,web,root,out,clean,owned):
    url=PAGES[kind]
    marker=url.split('/')[2]
    def focus():
        return execute('sh','-c','dumpsys window displays | grep mCurrentFocus | head -1')
    def state():
        f,nodes=web.stable_ui(focus,ui)
        s=web.page_state(f,nodes,marker,pid,execute('pidof',CHROME))
        if s=='通过':
            exact=any(str(n.get('text','')).removeprefix('https://').rstrip('/')==
                      url[8:].rstrip('/') for n in nodes if n.get('package')==CHROME)
            return 'ready' if exact else 'origin'
        return s
    pid=execute('pidof',CHROME)
    require(pid.isdecimal(),'Chrome 不在运行')
    start=time.monotonic()
    meta=dict(url=url,state='missing')
    prefix=m['name']+m['chartSuffix']+'-'+kind
    reason='等待外页'
    for i in range(8):
        if i in (0,3):
            owned(m)
            execute('am','start','-W','-a','android.intent.action.VIEW','-d',url,'-p',CHROME)
        time.sleep(1.35 if i==0 else 1.2)
        status=state()
        if status not in ('ready','origin'):
            reason=status
            if status in ('进程退出或变化','权限或对话框遮挡'):
                break
            continue
        owned(m)
        image=shot(m,root,clean)
        if status=='ready' and toolbar_hint(image):
            # The two fixed-size MDN samples have empty space below the
            # canvas. Dismiss only a verified coach mark, never a dialog.
            if kind in ('webgl','canvas') and not meta.get('toolbarHint'):
                owned(m)
                execute('input','tap',str(image.width*4//5),str(image.height*2//3))
                meta['toolbarHint']=True
            reason='工具栏提示遮挡'
            continue
        rect=box(image,kind)
        if rect and kind=='canvas':
            colors=image.crop(rect).resize((100,76),Image.Resampling.NEAREST).getcolors(7600)
            if max(n for n,_ in colors)>380:
                rect=None
        if not rect:
            reason='未检测到示例图形'
            if i in (2,4,7):
                image.resize((240,round(240*image.height/image.width))).save(out/(prefix+'-diagnostic.png'))
            continue
        time.sleep(.45)
        owned(m)
        second=shot(m,root,clean)
        if toolbar_hint(second) or box(second,kind)!=rect or state()!=status:
            reason='图形区域或窗口改变'
            continue
        patch=image.crop(rect)
        if patch.tobytes()!=second.crop(rect).tobytes():
            reason='两次截图不一致'
            continue
        path=out/(prefix+'.png')
        patch.save(path)
        meta.update(state='captured',address=status,rect=rect,screen=image.size,
                    hash=hashlib.sha256(patch.tobytes()).hexdigest(),file=path.name,
                    png=hashlib.sha256(path.read_bytes()).hexdigest(),
                    modules=modules(command,CHROME),attempt=i+1)
        break
    else:
        meta['reason']=reason
    if meta['state']!='captured':
        meta['reason']=reason
        if status in ('ready','origin'):
            meta.update(address=status,modules=modules(command,CHROME))
    meta['seconds']=round(time.monotonic()-start,2)
    return meta


def pick(options,by):
    shared={x['model'] for x in by[15]} & {x['model'] for x in by[16]}
    common=next((x for x in sorted(options,key=lambda x:(not x['builtin'],x['model']))
                 if x['model'] in shared),None)
    newest=sorted(options,key=lambda x:(x['mtime'],x['native'],x['model']),reverse=True)
    chosen=([common] if common else [])+[x for x in newest if x!=common]
    require(len({x['model'] for x in chosen[:3]})==3,'每版需要三个不同档案')
    return chosen[:3]


def external(m,report,execute,command,sample,api):
    web=SimpleNamespace(**{k:api[k] for k in ('stable_ui','page_state')})
    def ui():
        api['owned'](m)
        return api['api']('/phones/'+m['id']+'/ui',timeout=16).get('elements',[])
    m.setdefault('chartSuffix','-default')
    pages=report['external']={}
    with api['watch_chrome'](execute,report):
        for kind in PAGES:
            pages[kind]=capture(m,kind,execute,ui,command,web,api['root'],api['out'],
                                api['clean'],api['owned'])
            sample(kind)
            require(pages[kind]['state']=='captured',kind+' '+pages[kind].get('reason','缺少图形'))


def compare(ms,idx,api,browser):
    def record(m,phase):
        r=m['result']
        row={k:copy.deepcopy(r[k]) for k in ('nativeGraphics','standaloneGraphics',
                 'plainGraphics','recreatedGraphics','browser','plainInstallation')}
        row['boardDriver']=r.get('boardDriver')
        row['boot']=m['activeBoot']
        row['boardGpu']=api['owned'](m).get('boardGpu',False)
        require(row['boardGpu']==(phase=='board'),'回读的图形设置不匹配')
        r.setdefault('gpuComparison',{})[phase]=row
    def toggle(m,on):
        api['close_boot'](m)
        api['finish_watch'](m)
        if m['result']['errors']:return
        api['action'](m,'stop',timeout=100)
        require(api['owned'](m)['status']=='stopped','未关机')
        api['api']('/phones/'+m['id'],dict(boardGpu=on),method='PUT')
        require(api['owned'](m).get('boardGpu',False)==on,'图形模式未保存')
        m['chartSuffix']='-board' if on else '-restored'
        api['boot'](m)
        require(api['owned'](m).get('boardGpu',False)==on,'重启后图形模式变化')
    def sample(m):
        api['live_services'](m,'校准前')
        api['launch'](m)
        for _ in range(80):
            api['collect'](m)
            if 'graphics' in m['logs']:break
            time.sleep(.5)
        api['native_check'](m)
    for m in ms:record(m,'default')
    for phase,label in [('board','板载兼容'),('restored','恢复默认')]:
        for title,fn in [('切换并启动',lambda m:toggle(m,phase=='board')),
                         ('验收 APK',sample),('独立程序',api['standalone_graphics']),
                         ('普通 APK',api['plain_graphics']),('Chrome',browser)]:
            api['save']('第 %d 组 · %s · %s'%(idx,label,title))
            api['pair'](fn,ms)
            if any(m['result']['errors'] for m in ms):return
        for m in ms:record(m,phase)


def verify(rep,out):
    from gpu_watch import healthy,matrix_ok
    rows=rep['rows']
    retry=rep.get('gpuRetryGroup')
    expected=1 if retry else 3
    require(len(rows)==2*expected and all(len({r['model'] for r in rows if r['os']==v})==expected for v in (15,16)),
            '图形对照机型不完整')
    for r in rows:
        group=r.get('gpuComparison',{})
        require(set(group)=={'default','board','restored'},'图形模式回归不完整')
        require(len({f['boot'] for f in group.values()})==3,'缺少独立启动')
        base=group['default']
        for name,f in group.items():
            board=name=='board'
            require(f['boardGpu']==board and bool(f['boardDriver'])==board,'模式未核实')
            require(all(f[key]['state']=='passed' for key in ('plainGraphics','recreatedGraphics',
                    'standaloneGraphics','nativeGraphics','browser')),'图形测试未通过')
            grid=f['nativeGraphics']['driverGrid']['state']
            require(grid=='not-applicable' if board else grid in ('passed','unavailable'),'校准分支不匹配')
            if board:
                family=f['boardDriver']['family'].lower()
                require(f['boardDriver']['verified'] and family and re.search(
                        r'(?<![a-z0-9])'+re.escape(family)+r'(?![a-z0-9])',f['plainGraphics']['renderer'],re.I),
                        '普通 APK 未使用板载 GPU')
            elif name=='restored':
                require(f['plainGraphics']['renderer']==base['plainGraphics']['renderer']
                        and grid==base['nativeGraphics']['driverGrid']['state'],'恢复模式不一致')
            b=f['browser']
            require(healthy(b) and matrix_ok(f),'监测或本地 WebGL 不完整')
            require(hashlib.sha256((out/b['screenshot']).read_bytes()).hexdigest()==b['sha256'],'本地截图不匹配')
            for k,url in PAGES.items():
                page=b['external'][k]
                path=out/page['file']
                require(page['url']==url and page['state']=='captured' and path.parent==out
                        and hashlib.sha256(path.read_bytes()).hexdigest()==page['png'],'外页截图不匹配')
                with Image.open(path) as image:
                    digest=hashlib.sha256(image.convert('RGB').tobytes()).hexdigest()
                require(digest==page['hash']==base['browser']['external'][k]['hash'],'外页像素不一致 '+k)
    rep['gpuRetryVerified' if retry else 'gpuComparisonVerified']=True
