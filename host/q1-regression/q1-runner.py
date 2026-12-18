"""R6. Only create disposable Android 15/16 Google Play instances on this board."""
import os,sys,time,json,hashlib,pathlib,re,subprocess,shutil,concurrent.futures,fcntl,uuid
import urllib.request as url,urllib.error
P=pathlib.Path
root=P.cwd()
os.umask(0o077)
lock=open('runner.lock','a')
fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
mode=sys.argv[1]
def now():return time.strftime('%Y-%m-%d %H:%M:%S')
def read(p):return json.loads(P(p).read_text())
def write(p,obj):
 p=P(p);q=p.with_suffix('.tmp')
 with q.open('w') as f:json.dump(obj,f,ensure_ascii=False,separators=(',',':'));f.flush();os.fsync(f.fileno())
 q.replace(p)
def sha(p):return hashlib.sha256(P(p).read_bytes()).hexdigest()
def require(ok,msg):
 if not ok:raise RuntimeError(msg)
def run(*args,timeout=25):
 x=subprocess.run(args,timeout=timeout,capture_output=True,text=True,errors='replace',env=clean)
 return x.stdout.strip() if x.returncode==0 else ''
def api(path,data=None,method=None,timeout=45):
 req=url.Request('http://127.0.0.1:8099/api'+path,data=None if data is None else json.dumps(data).encode(),headers={'Content-Type':'application/json','Authorization':'Bearer '+token},method=method)
 with url.urlopen(req,timeout=timeout) as f:
  raw=f.read()
  return json.loads(raw) if raw.strip() else {}
def err(e):
 if isinstance(e,RuntimeError):return str(e)[:140]
 if isinstance(e,urllib.error.HTTPError):return 'HTTP '+str(e.code)
 return type(e).__name__
def targets(p):return p.get('androidVersion') in (15,16) and p.get('gapps') is True
def phones():return api('/phones')
def matches(p,m):
 return targets(p) and p['modelId']==m['model'] and p['androidVersion']==m['os'] and p['name']==m['name'] and p['id']==m['id'] and re.fullmatch('[0-9a-f]{12}',p['id'])
def owned(m):
 p=next((p for p in phones() if p['id']==m['id']),None)
 require(p and matches(p,m),'临时机身份变化，停止操作')
 return p
token=os.environ.pop('PP_TOKEN')
clean=dict(os.environ)
folder=root.parent/'models'/'models'
def trash(m):
 for t in api('/trash') or []:
  if t.get('phoneId')==m['id'] and re.fullmatch(r'[A-Za-z0-9_-][A-Za-z0-9_.-]+',t['name']):
   api('/trash/'+t['name'],method='DELETE',timeout=120)
def clear(records):
 failed=[]
 for m in records:
  try:
   require(re.fullmatch('R6QA-[a-f0-9]{12}-(15|16)-[0-9]+',m['name']) and re.fullmatch('[0-9a-f]{12}',m['id']),'临时标识无效')
   if any(p['id']==m['id'] for p in phones()):
    if owned(m)['status']!='stopped':api('/phones/'+m['id']+'/stop',{},timeout=120)
    require(owned(m)['status']=='stopped','未停止')
    api('/phones/'+m['id'],method='DELETE',timeout=120)
   trash(m)
   require(not (root.parent/'phones'/m['id']).exists() and all(p['id']!=m['id'] for p in phones()),'清理待确认')
  except Exception:failed.append(m)
 write('owned.json',failed)
 return not failed
def recovery():
 pending=read('owned.json') if P('owned.json').exists() else []
 last=read('latest.json') if P('latest.json').exists() else {}
 if not pending and last.get('state')!='running':return
 for t in range(12):
  try:phones();break
  except Exception:time.sleep(3)
 cleaned=clear(pending)
 last.update(state='interrupted',phase='上次运行中断，已检查临时实例',end=now(),clean=cleaned)
 write('latest.json',last)
if mode=='recover':
 recovery();sys.exit()
require(mode in ['standard','full','quick','startup'],'模式错误')
previous=read('latest.json') if P('latest.json').exists() else {}
key=uuid.uuid4().hex[:12]
rep=dict(id=key,mode=mode,version=sys.argv[2],state='running',started=now(),phase='检查资源',rows=[],errors=[],warnings=[],clean=False)
out=root/key;out.mkdir()
def save(phase=None):
 if phase:rep['phase']=phase
 write(out/'result.json',rep);write('latest.json',rep)
save()
def pair(fn,ms):
 with concurrent.futures.ThreadPoolExecutor(2) as ex:
  jobs=[ex.submit(fn,m) for m in ms]
  for job,m in zip(jobs,ms):
   try:job.result()
   except Exception as e:m['result']['errors'].append(err(e))
def select():
 by={15:[],16:[]};skipped=0
 for f in sorted(folder.glob('*.json')):
  try:
   j=read(f)
   if j.get('id')!=f.stem or (j.get("q1Validation") or {}).get("blocked"):continue
   ts={s['type'] for s in j.get('sensors',[])}
   fs={x.split('=')[0] for x in j.get('features',[])}
   for v in (15,16):
    if v not in j.get('androidVersions',[]):continue
    by[v].append(dict(model=f.stem,os=v,path=f,mtime=f.stat().st_mtime_ns,nfc='android.hardware.nfc' in fs,cam=len(j.get('cameras',[])),mics=len((j.get('audio') or {}).get('microphones',[])),hinge=36 in ts,steps=bool({18,19}&ts or {'android.hardware.sensor.stepcounter','android.hardware.sensor.stepdetector'}&fs),types=len(ts),features=bool(fs)))
  except Exception:skipped+=1
 if skipped:rep['warnings'].append('跳过无法解析的档案 '+str(skipped))
 def pick(a):
  require(a,'缺少对应版本的可用机型')
  best=max(a,key=lambda x:(x['steps'],x['nfc'],x['hinge'],x['mics']>1,x['cam'],x['types']))
  chosen=[best]
  if mode=='full':
   for other in [max(a,key=lambda x:x['mtime']),min(a,key=lambda x:(x['nfc'],x['types'])),max(a,key=lambda x:x['cam'])]:
    if other not in chosen:chosen.append(other)
  return chosen
 a,b=map(pick,[by[15],by[16]])
 return [[l[i%len(l)] for l in [a,b]] for i in range(max(len(a),len(b)))]
def addrow(v,model):
 res={'os':v,'model':model,'errors':[],'warnings':[],'checks':[],'boots':[]}
 rep['rows'].append(res);return res
def check(r,name,actual,want,ok=None):
 ok=actual==want if ok is None else ok
 r['checks'].append([name,actual,want,ok])
 if not ok:r['errors'].append(name)
def cmd(m,*args,timeout=25):
 return run('docker','exec','pp-'+m['id'],*args,timeout=timeout)
def agent(m,*args,timeout=25):
 return run('/opt/prism-phone/prism-phone-agent','pp-cmdc',str(root.parent/'phones'/m['id']/'ppc/s'),'--',*args,timeout=timeout)
def action(m,path,body={},timeout=45):
 owned(m);return api('/phones/'+m['id']+'/'+path,body,timeout=timeout)
# R6.1 diagnostic data is private to disposable, owned store regression boots.
import threading

def pressure():
 values=list(map(int,P('/proc/stat').read_text().splitlines()[0].split()[1:9]))
 a={'ticks':sum(values),'idle':values[3],'wait':values[4],
    'freeMiB':int(re.search(r'MemAvailable:\s+(\d+)',P('/proc/meminfo').read_text())[1])//1024,
    'load1':float(P('/proc/loadavg').read_text().split()[0])}
 for dev in ('cpu','memory','io'):
  try:
   for kind,total in re.findall(r'^(some|full) .*?total=(\d+)',P('/proc/pressure/'+dev).read_text(),re.M):
    a[dev+kind]=int(total)
  except OSError:pass
 return a

def interval(a,b,dt):
 total=max(1,b['ticks']-a['ticks'])
 wait=b['wait']-a['wait']
 d=dict(cpuPct=round(100*(1-(b['idle']-a['idle']+wait)/total),1),
        ioWaitPct=round(100*wait/total,1),freeMiB=b['freeMiB'],load1=b['load1'])
 for k in b:
  if k in a and k.endswith(('some','full')):d[k]=round(100*(b[k]-a[k])/max(1,dt*1e6),2)
 return d

class Board:
 def __init__(self,idx):
  self.idx=idx
  self.base=time.monotonic()
  self.path=out/('board-%d.jsonl'%idx)
  self.stop=threading.Event()
  self.rows=[]
  self.errors=0
  self.thread=threading.Thread(target=self.record,daemon=True)
  self.thread.start()
 def elapsed(self):return round(time.monotonic()-self.base,3)
 def record(self):
  last=None
  try:
   with self.path.open('x',buffering=1) as f:
    while True:
     t=time.monotonic()
     try:
      cur=pressure()
      if last is not None:
       row=dict(t=self.elapsed(),epoch=round(time.time(),3),dt=round(t-prev,3),**interval(last,cur,t-prev))
       f.write(json.dumps(row,separators=(',',':'))+'\n')
       self.rows.append(row)
      prev,last=t,cur
     except Exception:self.errors+=1
     if self.stop.wait(2):break
  except Exception:self.errors+=1
 def close(self):
  self.stop.set();self.thread.join(4)
  if self.thread.is_alive() or self.errors or not self.rows:rep['warnings'].append('第 %d 组板子负载采集不完整'%self.idx)

def sanitize(s):
 s=re.sub(r'(?i)(?:\w+://|content:|/data/|/storage/|/sdcard/)\S+|\S+@\S+|(?:\d{1,3}\.){3}\d{1,3}|\b\d{7,}\b','[hidden]',s)
 s=re.sub(r'(?i)\b(token|secret|password|authorization|cookie|bearer|api[_-]?key)\b.*','[hidden]',s)
 return re.sub(r'[\x00-\x1f]+',' ',s)[:350]

def decode_event(line):
 match=re.search(r'^\s*(\d{9,}\.\d+)\s+.*?\b(am_anr|am_crash)\s*:\s*(\[.*\])\s*$',line)
 if not match:return
 stamp,tag,raw=match.groups()
 parts=raw[1:-1].split(',',4)
 if len(parts)!=5 or not parts[0].strip().isdigit() or not parts[1].strip().isdigit():return
 proc=parts[2].strip()
 if not re.fullmatch(r'[\w.:\-$]{1,180}',proc):return
 return dict(kind=tag,epoch=float(stamp),user=int(parts[0]),pid=int(parts[1]),process=proc,reason=sanitize(parts[4].strip()))

def frames(raw,event):
 for chunk in re.split(r'(?m)^----- pid ',raw)[1:]:
  if not chunk.startswith(str(event['pid'])+' at '):continue
  proc=re.search(r'(?m)^Cmd line:\s*(\S+)',chunk)
  if not proc or proc[1]!=event['process']:continue
  block=re.search(r'(?ms)^"main"[^\n]*\n(.*?)(?:\n\n|\n"|\Z)',chunk)
  if block:
   return [sanitize(x.strip()) for x in block[1].splitlines() if re.match(r'^\s*(at |native: #|[-] (waiting|locked|sleeping))',x)][:28]
 return []

def context_for(m,event):
 # Only the relevant main thread is persisted. Check both pid and process.
 if event['kind']!='am_anr':return
 if not event.get('main'):
  script="""for file in $(ls -t /data/anr/anr_* 2>/dev/null | head -5); do
    ts=$(stat -c %Y "$file") || continue
    [ "$ts" -ge "$1" ] && [ "$ts" -le "$2" ] || continue
    head -c 196608 "$file"
   done"""
  ts=int(event['epoch'])
  raw=cmd(m,'sh','-c',script,'sh',str(ts-10),str(ts+120),timeout=6)
  event['main']=frames(raw,event)
 if not event.get('activityReason'):
  try:
   raw=agent(m,'sh','-c','dumpsys -t 5 activity lastanr 2>/dev/null | head -c 12000',timeout=7)
  except Exception:raw=''
  # Validate the process and PID together. An unrelated lastanr is never linked.
  for source in ('lastanr','ActivityManager'):
   if source=='ActivityManager':
    raw=cmd(m,'sh','-c','logcat -b system -d -v raw -s ActivityManager:E "*:S" | tail -c 65536',timeout=6)
   for block in reversed(re.split(r'(?m)^\s*ANR in ',raw)[1:]):
    if not re.match(re.escape(event['process'])+r'(?:\s|$)',block):continue
    if not re.search(r'(?m)^\s*PID:\s*'+str(event['pid'])+r'\s*$',block):continue
    reason=re.search(r'(?m)^\s*Reason:\s*(.+)$',block)
    if reason:
     event['activityReason']=sanitize(reason[1]);event['reasonSource']=source
     break
   if event.get('activityReason'):break
 event['missing']=[v for k,v in [('main','未取得匹配的主线程栈'),('activityReason','未取得匹配的系统原因摘要')] if not event.get(k)]

class Watch:
 def __init__(self,m,start):
  self.m=m; self.board=m['board'];self.start=start
  self.stop=threading.Event();self.seen=set();self.closed=False
  current=m['result'].setdefault('diagnostics',[])
  self.d=dict(file=m['name']+'-boot%d.json'%(len(current)+1),board=self.board.path.name,
              os=m['os'],model=m['model'],image=m['image'],profileSHA256=m['result']['profileSHA256'],
              start=self.board.elapsed(),epoch=round(time.time(),3),samples=0,missed=0,events=[],stages={},missing=[])
  current.append(self.d)
  self.io=threading.Lock()
  self.thread=threading.Thread(target=self.watch,daemon=True)
 def mark(self,name):
  self.d['stages'].setdefault(name,round(time.monotonic()-self.start,2))
 def warn(self,s):
  if s not in self.d['missing']:self.d['missing'].append(s)
 def persist(self):
  with self.io:
   try:write(out/self.d['file'],self.d)
   except Exception:self.warn('取证文件写入失败')
 def watch(self):
  while not self.stop.wait(4):
   try:self.scan()
   except Exception:self.d['missed']+=1
 def scan(self,final=False):
  p=owned(self.m)
  if p['status'] not in ('starting','running'):return False
  d=self.d
  init=p.get('gmsInit') or {}
  if init.get('boot') and init.get('boot')!=self.m.get('previousBoot'):
   if d.get('run') and init['boot']!=d['run']:
    self.warn('启动编号已变化');return False
   d['run']=init['boot']
  # No user logs or whole trace files are written to the report.
  script='echo boot=$(getprop sys.boot_completed); logcat -b events -d -v epoch -s am_anr:V am_crash:V "*:S" 2>/dev/null && echo Q1_SCAN_OK'
  raw=cmd(self.m,'sh','-c',script,timeout=8)
  if raw.startswith('boot=1'):self.mark('android')
  if not raw.endswith('Q1_SCAN_OK'):
   d['missed']+=1;return False
  d['samples']+=1
  if d['samples']==1:
   self.mark('firstLogScan');self.persist()
  for line in raw.splitlines():
   if not re.search(r'\bam_(?:anr|crash)\s*:',line):continue
   e=decode_event(line)
   if not e:
    self.warn('存在无法解析的应用故障事件');continue
   key=tuple(e[k] for k in ('epoch','kind','user','pid','process'))
   if key in self.seen:continue
   self.seen.add(key)
   if len(d['events'])>=12:self.warn('单次启动故障超出 12 条，仅保留前 12 条');continue
   e['noticedAt']=self.board.elapsed()
   e['load']=min(self.board.rows,key=lambda x:abs(x['epoch']-e['epoch']),default=None)
   if e['load'] and abs(e['load']['epoch']-e['epoch'])>5:e['load']=None
   e['observedLoad']=self.board.rows[-1] if self.board.rows else None
   d['events'].append(e)
   self.persist()
   if self.stop.is_set() and not final:continue
   try:context_for(self.m,e)
   except Exception:e['missing']=['上下文采集异常']
   self.persist()
  if final:
   for e in d['events'][:3]:
    if e.get('missing'):
     try:context_for(self.m,e)
     except Exception:pass
  return True
 def close(self):
  if self.closed:return
  self.closed=True;self.stop.set();self.thread.join(30)
  d=self.d;r=self.m['result']
  if self.thread.is_alive():self.warn('采集线程退出超时')
  else:
   try:
    if not self.scan(True):self.warn('停止前无法复查事件')
   except Exception:self.warn('停止前事件复查异常')
  d['end']=self.board.elapsed()
  window=[x for x in self.board.rows if d['start']<=x['t']<=d['start']+d['stages'].get('ready',d['end'])]
  if window:
   d['loadSummary']={'samples':len(window),'minFreeMiB':min(x['freeMiB'] for x in window)}
   for k in ('cpuPct','ioWaitPct','cpusome','iosome','memorysome'):
    vals=[x[k] for x in window if k in x]
    if vals:d['loadSummary'][k]={'mean':round(sum(vals)/len(vals),2),'peak':max(vals)}
  if not d['samples']:self.warn('未读取到事件缓冲区')
  for k,tag in [('anr','am_anr'),('crashes','am_crash')]:
   if d.get(k,0)>sum(e['kind']==tag for e in d['events']):self.warn(tag+' 计数高于已提取记录')
  if d['events']:
   for e in d['events']:
    msg=e['kind']+' '+e['process']
    if msg not in r['errors']:r['errors'].append(msg)
  if d.get('anr') and not any(e['kind']=='am_anr' for e in d['events']):
   try:
    last=agent(self.m,'sh','-c','dumpsys -t 5 activity lastanr | head -c 12000',timeout=7)
    # It may belong to another trigger, so never assign this to a specific event.
    d['unconfirmedLastAnr']=[sanitize(x.strip()) for x in last.splitlines() if x.strip().startswith(('ANR in ','Reason:','PID:','ANR time:'))][:4]
   except Exception:self.warn('无法读取 lastanr')
  self.persist()
  if d['missing']:
   r['warnings'].extend(d['missing'])
   r['errors'].append('故障取证不完整')
def finish_watch(m):
 if m.get('watch'):m['watch'].close()

def health(p,r,label):
 t=p.get('storeHealth') or {};h=p.get('hardwareCheck') or {};n=p.get('net') or {};i=p.get('gmsInit') or {}
 check(r,label+'设备自检',h.get('state'),'ok')
 check(r,label+'服务状态',t.get('state'),'ok / notice',t.get('state') in ('ok','notice'))
 check(r,label+'联网',bool(n.get('ok') and n.get('validated') and n.get('https') and n.get('boot')==i.get('boot')),True)
 check(r,label+'Google 服务',i.get('state'),'complete')
 for a in ['crashes','fatal','anr','restarts']:check(r,label+a,t.get(a),0)
 r['warnings']=sorted(set(r['warnings']+t.get('notes',[])+h.get('defaults',[])+t.get('issues',[])+h.get('issues',[])))
 r['status']=t
def quick(p):
 r=addrow(p['androidVersion'],p['modelId'])
 initial=(p.get('storeHealth') or {}).get('samples',0)
 api('/phones/'+p['id']+'/health-check',{})
 for _ in range(50):
  time.sleep(1);q=next(z for z in phones() if z['id']==p['id'])
  if (q.get('storeHealth') or {}).get('samples',0)>initial:health(q,r,'重查');return
 r['errors'].append("刷新超时")
def boot(m):
 r=m['result'];t=time.monotonic();p=owned(m)
 require(p['status']=='stopped','非停止状态')
 last=(p.get('gmsInit') or {}).get('boot')
 m['previousBoot']=last
 w=m['watch']=Watch(m,t);w.thread.start()
 action(m,'start',timeout=180)
 w.mark('startReturned')
 while time.monotonic()-t<235:
  p=owned(m)
  i=p.get('gmsInit') or {}
  if i.get('boot') and i['boot']!=last:
   w.d['run']=i['boot']
   if (p.get('settings') or {}).get('state')=='applied':w.mark('settings')
   if i.get('state')=='complete':w.mark('gms')
   net=p.get('net') or {}
   if net.get('ok') and net.get('boot')==i['boot']:w.mark('net')
   status=p.get('storeHealth') or {}
   for k in ('anr','crashes'):
    w.d[k]=max(w.d.get(k,0),status.get(k,0))
   if status.get('samples'):w.mark('health')
  if p['status']=='running' and (p.get('settings') or {}).get('state')=='applied' and (p.get('gmsInit') or {}).get('state')=='complete' and p['gmsInit']['boot']!=last and (p.get('storeHealth') or {}).get('samples',0)>=2 and (p.get('net') or {}).get('ok'):break
  time.sleep(3)
 else:raise RuntimeError('开机、设备自检或联网未就绪')
 im=run('docker','inspect','--format','{{.Image}}','pp-'+m['id'])
 require(im and im==m['image'],'镜像校验失败')
 require(all(agent(m,'pm','path',k).startswith('package:') for k in ['com.android.vending','com.google.android.gms']),'商店包不存在')
 require(cmd(m,'getprop','ro.build.version.release')==str(m['os']),'安卓版本不符')
 w.mark('ready')
 w.persist()
 r['boots'].append(dict(seconds=round(time.monotonic()-t,1),run=p['gmsInit']['boot']))
 health(p,r,'启动'+str(len(r['boots']))+' ')
pkg='test.qphone.qa'
def install(m):
 owned(m)
 dest='/data/local/tmp/Q1Test.apk'
 subprocess.run(['docker','cp','q1check.apk','pp-'+m['id']+':'+dest],capture_output=True,timeout=25,env=clean,check=True)
 cmd(m,'chmod','644',dest)
 for attempt in range(2):
  status=agent(m,'pm','install','-r',dest,timeout=155)
  if agent(m,'pm','path',pkg).startswith('package:'):break
  m['result']['warnings'].append('安装等待超时或未通过，第 '+str(attempt+1)+' 次')
 else:raise RuntimeError('验收应用安装失败')
def grant_for_probe(m):
 # Only the disposable test package on a verified, owned instance.
 owned(m)
 required=['CAMERA','RECORD_AUDIO','ACTIVITY_RECOGNITION','BLUETOOTH_CONNECT','BLUETOOTH_SCAN','BLUETOOTH_ADVERTISE']
 def missing():
  text=agent(m,'dumpsys','package',pkg)
  return [p for p in required if 'android.permission.'+p+': granted=true' not in text]
 for attempt in range(2):
  absent=missing()
  if not absent:break
  for k in absent:agent(m,'pm','grant',pkg,'android.permission.'+k)
  time.sleep(0.75)
 failed=missing()
 m['result']['permissionErrors']=failed
 require(not failed,'测试应用缺少权限 '+','.join(failed))
def reboot(m):
 finish_watch(m)
 if m['result']['errors']:return
 action(m,'stop',timeout=100);boot(m)
 check(m['result'],'重启后保留测试应用',agent(m,'pm','path',pkg).startswith('package:'),True)
def launch(m):
 grant_for_probe(m)
 m['logs']={};m['battery']=set();m['events']={}
 agent(m,'am','start','-W','-n',pkg+'/.Main','--es','k',key,timeout=40)
 for _ in range(12):
  collect(m)
  if 'info' in m['logs']:
   i=m['logs']['info']
   require('missing' in i and not i['missing'],'应用权限未生效 '+','.join(i.get('missing',[])))
   m['result']['listeners']={k:i.get(k) for k in ['sub1','sub8','sub18','sub19']}
   require(not m['steps'] or (i.get('sub18') and i.get('sub19')),'应用未能订阅计步通道')
   return
  time.sleep(1)
 raise RuntimeError("应用启动缺少样本")
def collect(m):
 text=cmd(m,'logcat','-d','-v','raw','-s','Q1SHORT:I','*:S',timeout=8)
 for l in text.splitlines():
  if not l.startswith(key+' '):continue
  s=l[len(key)+1:];data=m['logs']
  if s.startswith('E '):
   _,t,v,stamp=s.split();m['events'][stamp]=(int(t),int(float(v)))
  if s.startswith('INFO '):data['info']=json.loads(s[5:])
  if s.startswith('T ') and '=' in s:
   k,v=s[2:].split('=',1);data[k]=v[:96]
  if s.startswith('B '):m['battery'].add(tuple(map(int,s[2:].split())))
  if s.startswith('ACC '):data['acc']=s[4:]
  if s=='DONE':data['done']=True
def result(m):
 r=m['result'];d=m['logs'];i=d['info'];p=owned(m)
 h=p['hardwareCheck']
 r['appErrors']={k:v for k,v in d.items() if isinstance(v,str) and v.startswith('ERR')}
 for k,v in r['appErrors'].items():r['errors'].append(k+' '+v)
 check(r,'应用完成',d.get('done'),True)
 check(r,'加速度回调',d.get('acc'),'true')
 check(r,'相机枚举',i.get('cameraCount'),h['expectedCameras'])
 for k in range(i['cameraCount']):
  v=d.get('cam'+str(k),'')
  check(r,'镜头 '+str(k),v,'JPEG',bool(re.match(r'^\d+x\d+:[1-9]\d*:',v)))
 if m['mics']:check(r,'内置麦克风',sum(x.startswith('15:') for x in i.get('mics',[])),m['mics'])
 else:r['warnings'].append('麦克风无档案，采用默认路由')
 check(r,'音频写入和读取',d.get('audioIO','').split(',')[:2],['9600','4800'])
 check(r,'GLES 像素回读',d.get('gl',''),"255 / 无错误",d.get('gl','').endswith(':255:0'))
 for k in ('video/avc','video/hevc'):
  for suffix in ('enc','dec'):
   v=d.get(k+suffix,'');check(r,k+' '+suffix,v,'4 帧',v.endswith(':4'))
 if m['features']:check(r,'NFC',d.get('nfc'),'enabled' if m['nfc'] else 'absent')
 if i['features'].get('bluetooth_le'):check(r,'BLE 接口',d.get('ble'),'true')
 ev=lambda t:[v for _,(s,v) in sorted(m['events'].items(),key=lambda e:int(e[0])) if s==t]
 if m['steps']:
  check(r,'计步累计',ev(19)[-1:], [m['stepsSent']])
  check(r,'步伐检测',len(ev(18)),m['stepsSent'])
 else:check(r,'无计步档案',i.get('sub18') or i.get('sub19'),False)
 check(r,'距离远近变化',ev(8),'远近远',len(ev(8))>=3 and ev(8)[0]>0 and min(ev(8))==0 and ev(8)[-1]>0)
 b=sorted(m['battery']);r['battery']=b
 full=h['designMah']*1000*(h.get('healthPercent') or 100)//100
 check(r,'电量、电压、电荷一致',bool(b) and all(a==q and v==3500+9*a and u==full*a//100 for a,q,v,u in b),True)
 old=(p.get('storeHealth') or {}).get('samples',0)
 action(m,'health-check')
 for _ in range(30):
  time.sleep(1);q=owned(m)
  if (q.get('storeHealth') or {}).get('samples',0)>old:break
 else:r['errors'].append('健康复查超时')
 health(q,r,'结束 ')
def evidence(m):
 # Only a disposable QA activity can be captured. Never capture a user's desktop.
 if not m['result']['errors']:return
 owned(m)
 if not any('mCurrentFocus' in line and pkg+'/' in line for line in cmd(m,'dumpsys','window','windows').splitlines()):return
 raw=subprocess.run(['docker','exec','pp-'+m['id'],'screencap','-p'],capture_output=True,timeout=12,env=clean).stdout
 if raw.startswith(b'\x89PNG') and len(raw)<10000000:
  f=out/(m['name']+'.png');f.write_bytes(raw);m['result']['screenshot']=f.name
routes={}
def perform(batch,idx,scenario=''):
 base=phones()
 rep['clean']=False
 require(all(p['status']=='stopped' for p in base),'有在用实例，深度测试已暂停')
 require(shutil.disk_usage(root).free>8*1024**3 and int(re.search(r'MemAvailable:\s+(\d+)',P('/proc/meminfo').read_text())[1])>5500000,'可用空间或内存不足')
 ps=sorted([x for x in api('/proxies') if x['protocol']=='clash' and x['id'] not in {p.get('proxyId') for p in base} and (x.get('check') or {}).get('ok') and x['check'].get('latencyMs',0)>0],key=lambda x:x['check']['latencyMs'])
 require(len(ps)>=2,'缺少两个空闲且检查通过的网络节点')
 if mode=='startup':
  if not routes:routes.update({15:ps[0]['id'],16:ps[1]['id']})
  choices={x['id']:x for x in ps}
  require(all(x in choices for x in routes.values()),'对照网络节点发生变化')
  ps=[choices[routes[m['os']]] for m in batch]
 board=Board(idx)
 ms=[dict(m,board=board) for m in batch];records=[]
 try:
  for m,x in zip(ms,ps):
   v=m['os'];r=m['result']=addrow(v,m['model'])
   if scenario:r['scenario']=scenario
   r['profileSHA256']=sha(m['path'])
   if mode=='startup':
    require(all(x['profileSHA256']==r['profileSHA256'] for x in rep['rows'] if x['os']==v),'对照档案发生变化')
   r['image']=m['image']=run('docker','image','inspect','--format','{{.Id}}',sys.argv[3 if v==15 else 4])
   require(m['image'].startswith('sha256:'),'镜像不可用')
   m['name']='R6QA-'+key+'-'+str(v)+'-'+str(idx)
   body=dict(modelId=m['model'],name=m['name'],androidVersion=v,gapps=True,proxyId=x['id'])
   got=api('/phones',body);m['id']=got['id']
   require(re.fullmatch('[0-9a-f]{12}',m['id']) and all(z['id']!=m['id'] for z in base),'临时 ID 异常')
   records.append({k:m[k] for k in ['id','name','os','model']})
   write('owned.json',records);owned(m)
  def failed():return any(m['result']['errors'] for m in ms)
  if mode=='startup':
   save('第 %d 组 · '%idx+scenario)
   if scenario=='错峰':
    pair(boot,ms[:1])
    if ms[0]['result']['errors']:return
    save('第 %d 组 · 错峰启动安卓 16'%idx)
    pair(boot,ms[1:])
   else:pair(boot,ms)
   for m in ms:check(m['result'],'来源档案未变',sha(m['path'])==m['result']['profileSHA256'],True)
   return
  for stage,fn in [('首次开机',boot),('安装验收应用',install),('二次开机',reboot),('应用采样',launch)]:
   save('第 %d 组 · '%idx+stage);pair(fn,ms)
   if failed():return
  save('第 %d 组 · 验证传感器和多媒体'%idx)
  for m in ms:
   m['stepsSent']=3 if m['os']==15 else 7
   action(m,'proximity',{'near':True})
   if m['steps']:action(m,'steps',{'count':m['stepsSent']})
   time.sleep(2.6);action(m,'proximity',{'near':False});time.sleep(.6)
   pair(collect,ms)
  for _ in range(70):
   pair(collect,ms)
   if all(m['logs'].get('done') for m in ms):break
   time.sleep(1)
  pair(result,ms)
  for m in ms:check(m['result'],'来源档案未变',sha(m['path'])==m['result']['profileSHA256'],True)
 finally:
  try:save('第 %d 组 · 清理临时实例'%idx)
  except OSError:rep['errors'].append('写入中间报告失败')
  try:
   pair(finish_watch,ms)
   board.close()
   if records:pair(evidence,[m for m in ms if 'id' in m])
  finally:rep['clean']=clear(records)
  require(rep['clean'],'临时实例清理未完成')
try:
 if P('owned.json').exists() and read('owned.json'):raise RuntimeError('上次临时机未清理，请先处理')
 if mode=='quick':
  candidates=[p for p in phones() if targets(p) and p['status']=='running']
  require(candidates,'当前没有运行中的 15/16 商店版')
  for p in candidates:quick(p)
  rep['clean']=True
 else:
  rep['apk']=sha('q1check.apk')
  selected=select()
  if mode=='startup':
   a,b=selected[0]
   for idx,(name,batch) in enumerate([('并发一',[a,b]),('单开 15',[a]),('单开 16',[b]),('错峰',[a,b]),('并发二',[a,b])],1):
    perform(batch,idx,name)
  else:
   for idx,batch in enumerate(selected,1):
    perform(batch,idx)
    if any(r['errors'] for r in rep['rows']):break
except Exception as e:rep['errors'].append(err(e))
finally:
 rep['end']=now()
 rep['state']='failed' if rep['errors'] or any(r['errors'] for r in rep['rows']) or not rep['rows'] or not rep['clean'] else 'passed'
 if previous.get('id'):
  rep['previous']={k:previous.get(k) for k in ['id','state','version','mode']}
  base={(r['os'],r['model'],r.get('scenario')):r for r in previous.get('rows',[])} if previous.get('mode')==mode else {}
  for r in rep['rows']:
   if (r['os'],r['model'],r.get('scenario')) in base:
    old=base[r['os'],r['model'],r.get('scenario')]
    r['newErrors']=sorted(set(r['errors'])-set(old['errors']))
    r['resolved']=sorted(set(old['errors'])-set(r['errors']))
 save('完成' if rep['state']=='passed' else '有未通过项目')
