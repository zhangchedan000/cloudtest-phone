"""R6. Only create disposable Android 15/16 Google Play instances on this board."""
import os,sys,time,json,hashlib,pathlib,re,subprocess,shutil,concurrent.futures,fcntl,uuid
import urllib.request as url,urllib.error
P=pathlib.Path
root=P.cwd()
os.umask(0o077)
lock=open('runner.lock','a')
fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
mode=sys.argv[1]
compare_gpu=mode=='full' and sys.argv[5:6]==['--compare-gpu']
gpu_group=None
if compare_gpu:
 if sys.argv[6:]:
  if len(sys.argv)!=8 or sys.argv[6]!='--group' or sys.argv[7] not in ('1','2','3'):
   raise RuntimeError('图形补测组号无效')
  gpu_group=int(sys.argv[7])
 if root.parent!=P('/mmc/pp-data') or not root.name.startswith('q1-graphics-exp-'):
  raise RuntimeError('图形对照仅支持独立试验目录')
 regular=root.parent/'q1-regression'
 regular_lock=open(regular/'runner.lock','a')
 fcntl.flock(regular_lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
 if (regular/'owned.json').exists() and json.loads((regular/'owned.json').read_bytes()):
  raise RuntimeError('上次常规回归未清理')
 import gpu_compare
def now():return time.strftime('%Y-%m-%d %H:%M:%S')
def read(p):return json.loads(P(p).read_text())
def write(p,obj):
 p=P(p);q=p.with_suffix('.tmp')
 with q.open('w') as f:json.dump(obj,f,ensure_ascii=False,separators=(',',':'));f.flush();os.fsync(f.fileno())
 q.replace(p)
 if p.name=='owned.json' and os.name=='posix':
  fd=os.open(str(p.parent),os.O_RDONLY)
  try:os.fsync(fd)
  finally:os.close(fd)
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
def reserve(records,m):
 # A missing response is ambiguous. Persist intent first and never infer
 # ownership by name, even if a matching phone has just appeared.
 intent={k:m[k] for k in ('name','os','model')}
 intent['priorTrash']=[t['name'] for t in api('/trash') or []]
 records.append(intent)
 write('owned.json',records)
 return intent
def trash(m):
 for t in api('/trash') or []:
  if (t.get('phoneId')==m['id'] and t.get('kind')=='delete' and 'priorTrash' in m
      and t['name'] not in m['priorTrash'] and re.fullmatch(m['id']+r'-[0-9]{8}-[0-9]{6}',t['name'])):
   api('/trash/'+t['name'],method='DELETE',timeout=120)
def trash_clean(m):
 return not any(t.get('phoneId')==m['id'] and t.get('kind')=='delete'
                and t['name'] not in m.get('priorTrash',[]) for t in api('/trash') or [])
def clear(records):
 failed=[]
 for m in records:
  try:
   require(m.get('id'),'创建结果未确认，保留待核对记录')
   require(re.fullmatch('R6QA-[a-f0-9]{12}-(15|16)-[0-9]+',m['name']) and re.fullmatch('[0-9a-f]{12}',m['id']),'临时标识无效')
   runID=read('latest.json').get('id')
   require(runID and m['name'].startswith('R6QA-'+runID+'-'+str(m['os'])+'-'),'任务归属不一致')
   if any(p['id']==m['id'] for p in phones()):
    if owned(m)['status']!='stopped':api('/phones/'+m['id']+'/stop',{},timeout=120)
    require(owned(m)['status']=='stopped','未停止')
    api('/phones/'+m['id'],method='DELETE',timeout=120)
   if 'priorTrash' in m:trash(m)
   require(trash_clean(m),'回收站残留待核对')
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
 last.update(state='interrupted',phase='上次运行中断，已检查临时实例' if cleaned else '临时实例归属或回收站待人工核对，请检查 owned.json',end=now(),clean=cleaned)
 write('latest.json',last)
if mode=='recover':
 recovery();sys.exit()
require(mode in ['standard','full','quick','startup','six','newest'],'模式错误')
if P('owned.json').exists() and read('owned.json'):raise RuntimeError('上次临时机未清理，请先处理')
previous=read('latest.json') if P('latest.json').exists() else {}
key=uuid.uuid4().hex[:12]
rep=dict(id=key,mode=mode,version=sys.argv[2],state='running',started=now(),phase='检查资源',rows=[],errors=[],warnings=[],clean=False)
out=root/key;out.mkdir()
def save(phase=None):
 if phase:rep['phase']=phase
 write(out/'result.json',rep);write('latest.json',rep)
save()
def install_progress(ms,phase,plain=False):
 # Only the coordinator writes latest.json. Read the workers' atomic snapshots
 # so a pending system confirmation is visible before the commit timeout.
 awaiting=[]
 for m in ms:
  try:
   detail=read(out/(m['name']+('-plain-install.json' if plain else '-install.json')))
  except (OSError,ValueError):continue
  if detail.get('state')!='pending' or not detail.get('snapshots'):continue
  s=detail['snapshots'][-1]
  if 'confirmation' in s.get('verification',[]) and 'denied' not in s.get('verification',[]):
   awaiting.append('安卓 '+str(m['os']))
 label=phase+(' · '+'、'.join(awaiting)+' 检测到系统确认请求，请查看临时机' if awaiting else '')
 if label!=rep['phase']:
  status=read(out/'result.json')
  status['phase']=label
  write(out/'result.json',status)
  write('latest.json',status)
  rep['phase']=label

def pair(fn,ms):
 with concurrent.futures.ThreadPoolExecutor(min(6,max(2,len(ms)))) as ex:
  jobs=[ex.submit(fn,m) for m in ms]
  if fn in (install,plain_graphics,prepare_chart):
   phase=rep['phase']
   while concurrent.futures.wait(jobs,timeout=3).not_done:
    install_progress(ms,phase,fn is not install)
  for job,m in zip(jobs,ms):
   try:job.result()
   except Exception as e:m['result']['errors'].append(err(e))
def profile_hash(j):
 return hashlib.sha256(json.dumps(j,sort_keys=True,separators=(',',':')).encode()).hexdigest()
def source_hash(m):
 if m['path'] is not None:return sha(m['path'])
 j=next(x for x in api('/models') if x['id']==m['model'])
 return profile_hash(j)
def select(catalog=None):
 by={15:[],16:[]};skipped=0
 entries=[(f,None) for f in sorted(folder.glob('*.json'))] if catalog is None else [(None,j) for j in catalog]
 for f,j in entries:
  try:
   if j is None:j=read(f)
   ident=j['id']
   if not ident or ident in ('.','..') or '/' in ident or chr(92) in ident:raise ValueError('model')
   if f is None and j.get('local'):f=folder/(ident+'.json')
   versions=j.get('androidVersions') or []
   if f is not None and not f.is_file():raise ValueError('profile')
   if (f is not None and ident!=f.stem) or (j.get("q1Validation") or {}).get("blocked"):continue
   modes=j.get('q1GpuModes',['default'])
   if not modes or (globals().get('compare_gpu') and not {'default','board'}.issubset(modes)):
    rep.setdefault('gpuSkipped',[]).append(dict(model=ident,modes=modes,reason='无可用模式' if not modes else '不支持双模式对照'))
    continue
   ts={s['type'] for s in j.get('sensors') or []}
   fs={x.split('=')[0] for x in j.get('features') or []}
   for v in (15,16):
    native=v in versions
    allowed=(j.get('q1Validation') or {}).get('targets')
    if v<min(versions,default=0) or (allowed is not None and v not in allowed):continue
    if not native and (mode!='full' or globals().get('compare_gpu')) and allowed is None:continue
    by[v].append(dict(model=ident,os=v,gpuModes=modes,boardGpu='default' not in modes,graphicsProfile={k:j.get(k) for k in ('gpuFamily','gpu')},path=f,mtime=f.stat().st_mtime_ns if f else 0,native=native,builtin=f is None,nfc='android.hardware.nfc' in fs,cam=len(j.get('cameras') or []),mics=len((j.get('audio') or {}).get('microphones') or []),hinge=36 in ts,steps=bool({18,19}&ts or {'android.hardware.sensor.stepcounter','android.hardware.sensor.stepdetector'}&fs),types=len(ts),features=bool(fs)))
  except Exception:skipped+=1
 if skipped:rep['warnings'].append('跳过无法解析的档案 '+str(skipped))
 def pick(a):
  require(a,'缺少对应版本的可用机型')
  original=[x for x in a if x['native']] or a
  best=max(original,key=lambda x:(x['steps'],x['nfc'],x['hinge'],x['mics']>1,x['cam'],x['types']))
  if mode=='newest':return [max(a,key=lambda x:(x['mtime'],x['native'],x['model']))]
  if globals().get('compare_gpu'):return gpu_compare.pick(a,by)
  if mode=='six':
   choices=[best]+[x for x in sorted(a,key=lambda x:(x['native'],x['mtime']),reverse=True) if x!=best]
   return [choices[i%len(choices)] for i in range(3)]
  chosen=[best]
  if mode=='full':
   options=[max(original,key=lambda x:x['mtime']),min(original,key=lambda x:(x['nfc'],x['types'])),max(original,key=lambda x:x['cam'])]
   for group in ([x for x in a if x['builtin']], [x for x in a if not x['native']]):
    if group:options.append(max(group,key=lambda x:(x['mtime'],x['types'],x['model'])))
   for other in options:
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

def fatal_events(raw,start):
 # A process line is evidence only for the same emitting PID and recent fatal.
 pending={};events=[]
 for line in raw.splitlines():
  hit=re.match(r'^\s*(\d+\.\d+)\s+(?:\S+\s+)?(\d+)\s+\d+\s+[FE]\s+(\S+?)\s*:\s*(.*)$',line)
  if not hit:continue
  epoch,pid,tag,msg=hit.groups()
  epoch=float(epoch);pid=int(pid)
  if epoch<start:continue
  if tag=='AndroidRuntime' and msg.startswith('FATAL EXCEPTION:'):
   event=dict(kind='java',epoch=epoch,pid=pid,process='unknown')
   pending[pid]=event
   events.append(event)
  elif tag=='AndroidRuntime' and pid in pending:
   proc=re.fullmatch(r'Process: ([\w.$:-]{1,180}), PID: (\d+)',msg)
   if proc and int(proc[2])==pid and 0<=epoch-pending[pid]['epoch']<=3:
    pending.pop(pid)['process']=proc[1]
  elif tag=='libc' and msg.startswith('Fatal signal '):
   event=dict(kind='native',epoch=epoch,pid=pid,process='unknown')
   signal=re.match(r'Fatal signal (\d{1,3})\b',msg)
   if signal:event['signal']=int(signal[1])
   proc=re.search(r'\bpid (\d+) \(([\w.$:-]{1,180})\)',msg)
   if proc and int(proc[1])==pid:event['process']=proc[2]
   events.append(event)
 return events

class Watch:
 def __init__(self,m,start):
  self.m=m; self.board=m['board'];self.start=start
  self.stop=threading.Event();self.seen=set();self.closed=False
  current=m['result'].setdefault('diagnostics',[])
  self.d=dict(file=m['name']+'-boot%d.json'%(len(current)+1),board=self.board.path.name,
              os=m['os'],model=m['model'],image=m['image'],profileSHA256=m['result']['profileSHA256'],
              start=self.board.elapsed(),epoch=round(time.time(),3),samples=0,missed=0,events=[],fatalEvents=[],crashSamples=0,stages={},missing=[])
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
  script='echo boot=$(getprop sys.boot_completed); logcat -b events -d -v epoch -s am_anr:V am_crash:V "*:S" 2>/dev/null && echo Q1_EVENTS_OK && logcat -b crash -d -v epoch -t 800 2>/dev/null && echo Q1_SCAN_OK'
  raw=cmd(self.m,'sh','-c',script,timeout=8)
  if raw.startswith('boot=1'):self.mark('android')
  events,split,crash=raw.partition('\nQ1_EVENTS_OK\n')
  if not split or not crash.endswith('Q1_SCAN_OK'):
   d['missed']+=1;return False
  d['crashSamples']+=1
  for event in fatal_events(crash,d['epoch']):
   prev=next((e for e in d['fatalEvents'] if (e['epoch'],e['pid'],e['kind'])==(event['epoch'],event['pid'],event['kind'])),None)
   if prev:
    if event['process']!='unknown':prev.update(event)
   elif len(d['fatalEvents'])<12:
    d['fatalEvents'].append(event)
    self.persist()
   else:self.warn('致命异常超过 12 条')
  raw=events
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
  peak=r.get('bootPeaks',{}).get(d.get('run'),{})
  for key in ('fatal','anr','crashes'):
   d[key]=max(d.get(key,0),peak.get(key,0))
  if d['fatal']>len(d['fatalEvents']):self.warn('致命异常计数高于已提取记录，进程未知')
  for e in d['fatalEvents']:
   if e['process']=='unknown':self.warn('致命异常缺少匹配的进程记录')
   r['errors'].append('fatal '+e['kind']+' '+e['process'])
  d['crashComplete']=bool(d['crashSamples'] and not self.thread.is_alive() and
    d['fatal']<=len(d['fatalEvents']) and all(e['process']!='unknown' for e in d['fatalEvents']) and not d['missing'])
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

def fresh_health(h):
 at=h.get('checkedAt')
 return type(at) in (int,float) and 0<at and -2<=time.time()-at<=60

def health(p,r,label):
 remember_health(r,p,label)
 t=p.get('storeHealth') or {};h=p.get('hardwareCheck') or {};n=p.get('net') or {};i=p.get('gmsInit') or {}
 valid=bool(i.get('boot') and fresh_health(t) and (not r.get('boots') or i['boot']==r['boots'][-1]['run']))
 check(r,label+'本轮健康采样有效',valid,True)
 check(r,label+'设备自检',h.get('state'),'ok')
 check(r,label+'服务状态',t.get('state'),'ok / notice',t.get('state') in ('ok','notice'))
 check(r,label+'联网',bool(n.get('ok') and n.get('validated') and n.get('https') and n.get('boot')==i.get('boot')),True)
 check(r,label+'Google 服务',i.get('state'),'complete')
 for a in ['crashes','fatal','anr','restarts']:check(r,label+a,t.get(a),0)
 r['warnings']=sorted(set(r['warnings']+((p.get('settings') or {}).get('notices') or [])+t.get('notes',[])+h.get('defaults',[])+t.get('issues',[])+h.get('issues',[])))
 # Keep both boots even when the last health snapshot no longer has the event.
 r.setdefault('bootHealth',[]).append(dict(stage=label.strip(),boot=i.get('boot'),state=t.get('state'),
   googleExits=t.get('googleRestarts'),moduleReloads=t.get('googleReloads',0),packageUpdates=t.get('googleUpdates',0),homeFrozenLines=t.get('homeFreezes'),
   checkedAt=t.get('checkedAt'),serviceChanges=i.get('startupChanges',0)))
 r['status']=t
 r['runtime']=h.get('readings',{})

def quick(p):
 r=addrow(p['androidVersion'],p['modelId'])
 initial=(p.get('storeHealth') or {}).get('samples',0)
 api('/phones/'+p['id']+'/health-check',{})
 for _ in range(50):
  time.sleep(1);q=next(z for z in phones() if z['id']==p['id'])
  require((q.get('gmsInit') or {}).get('boot')==(p.get('gmsInit') or {}).get('boot'),'重查时启动编号变化')
  if (q.get('storeHealth') or {}).get('samples',0)>initial and fresh_health(q['storeHealth']):health(q,r,'重查');return
 r['errors'].append("刷新超时")
def remember_health(r,p,stage):
 h=p.get('storeHealth') or {}; i=p.get('gmsInit') or {}
 if not i.get('boot'):return
 peak=r.setdefault('bootPeaks',{}).setdefault(i['boot'],{})
 for key in ('googleRestarts','googleReloads','googleUpdates','homeFreezes','anr','crashes','fatal','restarts'):
  peak[key]=max(peak.get(key,0),h.get(key) or 0)
 if h.get('state')=='error':
  peak.setdefault('errorStage',stage)
  peak.setdefault('issues',h.get('issues') or [])

def require_clean_peak(r,boot,stage):
 peak=r.get('bootPeaks',{}).get(boot,{})
 require('errorStage' not in peak,stage+' 服务健康检查失败 '+','.join(peak.get('issues',[])))
 require(not any(peak.get(k,0) for k in ('anr','fatal','crashes','restarts')),stage+' 发现异常退出、无响应或核心进程变化')

def live_services(m,stage,refresh=False):
 # Pair live PIDs with a healthy sample from the same boot.
 start=time.monotonic()
 previous=''
 consecutive=0
 r=m['result']
 expected=m.get('activeBoot') or (r['boots'][-1]['run'] if r.get('boots') else None)
 minimum=-1
 while time.monotonic()-start<125:
  p=owned(m)
  require(p['status']=='running','设备不在运行')
  i=p.get('gmsInit') or {}
  t=p.get('storeHealth') or {}
  if expected is None:expected=i.get('boot')
  require(expected and i.get('boot')==expected,stage+' 启动编号缺失或变化')
  remember_health(r,p,stage)
  require_clean_peak(r,expected,stage)
  if refresh:
   minimum=t.get('samples',0)
   action(m,'health-check')
   refresh=False
  pair=agent(m,'sh','-c',"""home=$(cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tail -1)
case "$home" in */*) home=${home%%/*};; *) exit 1;; esac
case "$home" in ""|android|*[!a-zA-Z0-9_.]*) exit 1;; esac
echo "$(pidof com.google.android.gms)|$(pidof "$home")" """,timeout=12)
  ok=(p.get('gmsInit') or {}).get('state')=='complete' and re.fullmatch(r'[1-9][0-9]*[|][1-9][0-9]*',pair)
  consecutive=(consecutive+1 if previous==pair else 1) if ok else 0
  previous=pair
  if consecutive>=3:
   # A process replacement can precede the background health poll.
   if ((t.get('pids') or {}).get('com.google.android.gms')!=pair.split('|')[0] or
       t.get('state') not in ('ok','notice') or t.get('samples',0)<=minimum or
       not fresh_health(t) or (p.get('net') or {}).get('boot')!=expected):
    if consecutive==3 or consecutive%5==0:action(m,'health-check')
    time.sleep(2)
    continue
   m['result'].setdefault('serviceChecks',[]).append(dict(stage=stage,seconds=round(time.monotonic()-start,1)))
   return p
  time.sleep(2)
 raise RuntimeError(stage+' Google 服务或桌面未恢复')

def close_boot(m):
 r=m['result']
 if not r.get('boots') or r.get('errors'):return
 label='关机前'+str(len(r['boots']))
 if r.get('scenario'):
  # Short startup comparisons otherwise end during the first module update.
  time.sleep(12)
 p=live_services(m,label,refresh=True)
 health(p,r,label+' ')
 peak=r['bootPeaks'][p['gmsInit']['boot']]
 recovered=sum(p['storeHealth'].get(k,0) for k in ('googleReloads','googleUpdates'))
 if peak.get('googleRestarts') and peak['googleRestarts']!=recovered:
  r['warnings'].append(label+' Google 退出原因或恢复未确认')
  peak['unconfirmed']=True
  r['errors'].append(label+' Google 服务恢复证据不足')

def boot(m):
 r=m['result'];t=time.monotonic();p=owned(m)
 require(p['status']=='stopped','非停止状态')
 last=(p.get('gmsInit') or {}).get('boot')
 m['previousBoot']=last
 m.pop('activeBoot',None)
 w=m['watch']=Watch(m,t);w.thread.start()
 action(m,'start',timeout=330 if mode=='six' else 180)
 w.d['startRequestSeconds']=round(time.monotonic()-t,2)
 w.mark('startReturned')
 while time.monotonic()-t<(510 if mode=='six' else 235):
  p=owned(m)
  i=p.get('gmsInit') or {}
  if i.get('boot') and i['boot']!=last:
   require(m.setdefault('activeBoot',i['boot'])==i['boot'],'开机过程中启动编号变化')
   w.d['run']=i['boot']
   remember_health(r,p,'开机')
   require_clean_peak(r,i['boot'],'开机')
   if (p.get('settings') or {}).get('state')=='applied':w.mark('settings')
   if i.get('state')=='complete':w.mark('gms')
   net=p.get('net') or {}
   if net.get('ok') and net.get('boot')==i['boot']:w.mark('net')
   status=p.get('storeHealth') or {}
   for k in ('anr','crashes','fatal'):
    w.d[k]=max(w.d.get(k,0),status.get(k,0))
   if status.get('samples'):w.mark('health')
  if p['status']=='running' and (p.get('settings') or {}).get('state')=='applied' and (p.get('gmsInit') or {}).get('state')=='complete' and m.get('activeBoot') and i.get('boot')==m['activeBoot'] and (p.get('storeHealth') or {}).get('samples',0)>=2 and (p.get('storeHealth') or {}).get('state') in ('ok','notice') and (p.get('net') or {}).get('ok'):break
  time.sleep(3)
 else:raise RuntimeError('开机、设备自检或联网未就绪')
 im=run('docker','inspect','--format','{{.Image}}','pp-'+m['id'])
 require(im and im==m['image'],'镜像校验失败')
 require(all(agent(m,'pm','path',k).startswith('package:') for k in ['com.android.vending','com.google.android.gms']),'商店包不存在')
 require(cmd(m,'getprop','ro.build.version.release')==str(m['os']),'安卓版本不符')
 p=live_services(m,'启动')
 w.mark('ready')
 w.persist()
 boot_row=dict(seconds=round(time.monotonic()-t,1),run=p['gmsInit']['boot'],startRequestSeconds=w.d['startRequestSeconds'])
 r['boots'].append(boot_row)
 if globals().get('compare_gpu') and (root.parent/'preinstall'/'AuroraStore.apk').is_file() and sha(root.parent/'preinstall'/'AuroraStore.apk')=='fd9c75d90d0f4a7c132b9b4a5a2cf1992a45e03b8d8ff988b7dcfbc0db2c4d11':
  digest=agent(m,'sh','-c','p=$(pm path com.aurora.store | head -n1); test -n "$p" && sha256sum "${p#package:}" | cut -d " " -f1')
  boot_row['aurora486']=digest=='83ead2873f1615e4ac87eafcba80dfb3f8c3969849f05faf1bcebeb9c1be2267'
  check(r,'Aurora 4.8.6 安装文件校验',boot_row['aurora486'],True)
 health(p,r,'启动'+str(len(r['boots']))+' ')
pkg='test.qphone.qa'
def qa_share_choice(xml,package):
 # Only the optional sample-upload consent for our disposable regression apps.
 import xml.etree.ElementTree as ET
 if package not in ('test.qphone.qa','test.qphone.chart'):return
 if not xml or len(xml)>256000 or '<!' in xml or '<hierarchy' not in xml:return
 try:tree=ET.fromstring(xml[xml.index('<hierarchy'):])
 except ET.ParseError:return
 nodes=list(tree.iter('node'))
 if any(n.get('package')!='com.android.vending' for n in nodes):return
 texts=[n.get('text') for n in nodes if n.get('text')]
 if len(texts)!=7 or texts[:3]!=['Google Play Protect','要傳送應用程式進行安全檢查嗎？',package]:return
 if texts[3]!='Play Protect 無法識別此應用程式。為保障你和其他使用者，請將應用程式傳送給 Google 進行安全檢查。':return
 if texts[-3:]!=['一律傳送不明應用程式','這次傳送','不要傳送']:return
 buttons=[n for n in nodes if n.get('clickable')=='true']
 if len(buttons)!=3:return
 b=buttons[-1]
 if b.get('enabled')!='true' or not any(n.get('text')=='不要傳送' for n in b.iter()):return
 m=re.fullmatch(r'\[(\d+),(\d+)\]\[(\d+),(\d+)\]',b.get('bounds',''))
 if m:
  x,y,r,d=map(int,m.groups())
  if x<r and y<d:return str((x+r)//2),str((y+d)//2)

class QAInstall:
 """One signed QA APK, one disposable phone. Keep only structured diagnostics."""
 def __init__(self,m,plain=False):
  self.m=m
  self.start=time.monotonic()
  self.deadline=self.start+330
  self.package='test.qphone.chart' if plain else pkg
  self.apk='chart.apk' if plain else 'q1check.apk'
  self.remote='/data/local/tmp/Q1Chart.apk' if plain else '/data/local/tmp/Q1Test.apk'
  self.expected=rep['chart' if plain else 'apk']
  self.file=out/(m['name']+('-plain-install.json' if plain else '-install.json'))
  self.socket=str(root.parent/'phones'/m['id']/'ppc/s')
  self.agent=['/opt/prism-phone/prism-phone-agent','pp-cmdc',self.socket,'--']
  self.docker=['docker','exec','pp-'+m['id']]
  self.report=m['result']['plainInstallation' if plain else 'installation']=dict(file=self.file.name,package=self.package,expectedSHA256=self.expected,
      started=now(),state='pending',steps=[],attempts=[],snapshots=[])
 def save(self):
  self.report['seconds']=round(time.monotonic()-self.start,2)
  write(self.file,self.report)
 def execute(self,stage,args,limit):
  remaining=self.deadline-time.monotonic()
  require(remaining>0,'验收安装总等待时间已到')
  start=time.monotonic()
  step=dict(stage=stage,at=round(start-self.start,2))
  self.report['steps'].append(step)
  try:
   x=subprocess.run(args,capture_output=True,text=True,errors='replace',
                    env=clean,timeout=min(limit,remaining))
   step['exit']=x.returncode
   # Capture error classes only. Never put a command, full log or package listing in the report.
   error=re.search(r'\b(?:INSTALL_(?:FAILED|PARSE_FAILED)_[A-Z0-9_]+|DeadObjectException|SecurityException|RemoteException)\b',
                   x.stdout+'\n'+x.stderr)
   if error:step['error']=error[0]
   return x.stdout if x.returncode==0 or error else ''
  except subprocess.TimeoutExpired:
   step['timeout']=True
   return ''
  except OSError as exc:
   step['error']=type(exc).__name__
   return ''
  finally:
   step['seconds']=round(time.monotonic()-start,2)
 def status(self):
  # Require a valid package listing even to declare absence. Compare the whole
  # signed base.apk, including its manifest, version and signing block.
  raw=self.execute('packages',self.agent+['cmd','package','list','packages','-f','--show-versioncode'],8)
  if not re.search(r'=com\.android\.vending(?:\s|$)',raw):return 'unknown'
  lines=[s for s in raw.splitlines() if re.search('='+re.escape(self.package)+r'(?:\s|$)',s)]
  if not lines:return 'absent'
  if len(lines)!=1:return 'unknown'
  match=re.fullmatch(r'package:(/data/app/\S+/base\.apk)='+re.escape(self.package)+r'\s+versionCode:(\d+)',lines[0].strip())
  if not match:return 'unknown'
  self.report['versionCode']=int(match[2])
  raw=self.execute('signedApk',self.agent+['sha256sum',match[1]],8)
  if not re.match(r'^[0-9a-f]{64}\s',raw):return 'unknown'
  self.report['installedSHA256']=raw[:64]
  return 'verified' if raw[:64]==self.expected else 'mismatch'
 @staticmethod
 def session(text,sid,package=None):
  # Ignore historical sessions. Missing/truncated sections must not look idle.
  active=re.search(r'(?ims)^[ \t]*Active install sessions:[ \t]*\r?\n(.*?)^[ \t]*(?:Finalized|Historical) install sessions:',text)
  if not active:return 'unknown'
  body=active[1].strip()
  ids=re.findall(r'(?im)^[ \t]*(?:Active +)?Session +(\d+)\s*:',body)
  if str(sid) in ids or (package or pkg) in body:return 'active'
  if body and not ids:return 'unknown'
  # Other Play updates may coexist on a fresh boot. A known session ID
  # distinguishes our commit, but unparsed session headers are inconclusive.
  if ids and len(ids)!=len(re.findall(r'(?im)^[ \t]*(?:Active +)?Session\b',body)):return 'unknown'
  return 'idle'
 def snapshot(self,attempt,reason):
  d=dict(reason=reason,at=now(),sessionId=attempt.get('sessionId'),session='unknown',focus='unknown',
         verification=[],load=self.m['board'].rows[-1] if self.m['board'].rows else None)
  self.report['snapshots'].append(d)
  try:
   raw=self.execute('sessions',self.agent+['sh','-c',
      "dumpsys -t 5 package | sed -n '/Active install sessions:/,/Historical install sessions:/p' | head -c 65536"],7)
   d['session']=self.session(raw,d['sessionId'],self.package)
   d['parseComplete']=d['session']!='unknown'
   raw=self.execute('focus',self.agent+['sh','-c','dumpsys -t 4 window displays | grep mCurrentFocus | head -1'],5)
   focus=next((s for s in raw.splitlines() if 'mCurrentFocus=' in s),'')
   name=re.search(r'([\w.]+/[\w.$]+)',focus)
   if name:
    d['focus']=name[1][:180] if name[1].startswith(('com.android.','com.google.android.',pkg+'/','test.qphone.chart/','android/')) else 'other'
   raw=self.execute('verification',self.docker+['sh','-c',
      'logcat -d -b main -b system -v brief -t 12000 | grep -F "'+self.package+'" | tail -40'],7)
   # Keep normalized observations. A scan failure alone is not a rejection.
   for pattern,label in [(r'VerifyApps.*verification requested','requested'),(r'Analysis scan failed','scanFailed'),
      (r'VerifyApps.*(?:response=|verification complete)','response'),
      (r'INSTALL_FAILED_VERIFICATION_FAILURE|INSTALL_FAILED_USER_RESTRICTED|INSTALL_FAILED_ABORTED','denied'),
      (r'PENDING_USER_ACTION|waiting for user','confirmation')]:
    if re.search(pattern,raw,re.I):d['verification'].append(label)
   if re.search('PlayProtect|PackageInstallerActivity|ConfirmInstall|VerifyApps.*Dialog',d['focus'],re.I):
    d['verification'].append('confirmation')
   attempt['blocked']=attempt.get('blocked',False) or bool(set(d['verification'])&{'denied','confirmation'})
  except Exception as ex:
   d['captureError']=type(ex).__name__
  if reason=='slow' and 'confirmation' in d.get('verification',[]) and not self.report.get('confirmationSeen'):
   self.report['confirmationSeen']=True
   self.m['result']['warnings'].append('安装时检测到系统确认请求，已保留系统验证设置')
  self.save()
  return d
 def decline_sample_upload(self,pending):
  if pending.done() or not self.m['name'].startswith('R6QA-'+rep['id']+'-'):return
  if self.expected not in ('7509279f3a0c4c820c479a60795339d019215e5ac1a0c75e150efff44b12aea4','81da5ede25d9b8345fa6431e4e23dd6aeb3803e57114f3e8d2c740706edfdee0'):return
  owned(self.m)
  script="""for f in /init.environ.rc /data/system/environ/classpath;do while read -r k n v;do [ "$k" = export ] && export "$n=$v";done < "$f";done;nsenter --mount=/proc/1/ns/mnt -- uiautomator dump /data/local/tmp/q1-qa-prompt.xml && cat /data/local/tmp/q1-qa-prompt.xml"""
  xml=agent(self.m,'sh','-c',script,timeout=12)
  pt=qa_share_choice(xml,self.package)
  if not pt or pending.done():return
  focus=agent(self.m,'sh','-c','dumpsys window | grep -m1 mCurrentFocus',timeout=6)
  if pending.done() or 'com.android.vending/com.google.android.finsky.protectdialogs.activity.PlayProtectDialogsActivity}' not in focus:return
  agent(self.m,'input','tap',*pt,timeout=6)
  self.report['sampleUpload']='decline-requested'
  self.save()
 def commit(self,attempt):
  args=self.agent+['cmd','package','install-commit',attempt['sessionId']]
  # Take a snapshot while a slow commit is still in progress, not only after
  # the command client has been stopped by the subprocess deadline.
  with concurrent.futures.ThreadPoolExecutor(1) as pool:
   pending=pool.submit(self.execute,'commit',args,155)
   raw=self.observe_commit(pending,attempt)
  step=next(x for x in reversed(self.report['steps']) if x['stage']=='commit')
  if step.get('timeout'):return 'timeout'
  if step.get('error'):return step['error']
  if step.get('exit')==0 and raw.strip()=='Success':return 'success'
  return 'unknown'
 def observe_commit(self,pending,attempt):
  # Verification can move to the foreground well after the first slow sample.
  # Observe the same session, never create another one while it is pending.
  delay=20
  while True:
   try:return pending.result(timeout=delay)
   except concurrent.futures.TimeoutError:
    if pending.done() or self.deadline-time.monotonic()<30:return pending.result()
    detail=self.snapshot(attempt,'slow')
    flags=detail.get('verification',[])
    if 'denied' in flags:return pending.result()
    if 'confirmation' in flags and not self.report.get('sampleUpload'):
     try:self.decline_sample_upload(pending)
     except Exception as e:self.report['consentCheck']=type(e).__name__
    delay=10
 def reconcile(self,attempt):
  # Only a verified signed APK can advance. A pending/ambiguous session
  # never permits another commit. Two consecutive idle checks close races.
  outcome=attempt['outcome']
  idle=0
  for index in range(4):
   if index:time.sleep(4)
   state=self.status()
   attempt['packageState']=state
   self.save()
   if state=='mismatch':raise RuntimeError('验收应用版本或签名包不符')
   if state=='verified':return True
   info=self.snapshot(attempt,'recheck')
   if attempt.get('blocked'):raise RuntimeError('验收应用被拒绝或等待用户确认')
   if state=='absent' and info['session']=='idle':
    idle+=1
    if idle>=2 and outcome in ('timeout','INSTALL_FAILED_VERIFICATION_TIMEOUT','DeadObjectException','RemoteException'):
     return False
   else:idle=0
   if time.monotonic()+5>=self.deadline:break
  raise RuntimeError('验收安装未确认，未重复提交')
 def run(self):
  m=self.m
  remote=self.remote
  report=self.report
  try:
   owned(m)
   require(sha(self.apk)==self.expected,'验收 APK 内容发生变化')
   for stage,args in [('copy',['docker','cp',self.apk,'pp-'+m['id']+':'+remote]),
                      ('chmod',self.docker+['chmod','644',remote])]:
    self.execute(stage,args,25)
    require(report['steps'][-1].get('exit')==0,'验收安装准备失败 '+stage)
   for number in (1,2):
    owned(m)
    attempt=dict(number=number)
    report['attempts'].append(attempt)
    self.save()
    created=self.execute('create',self.agent+['cmd','package','install-create']+([] if self.package=='test.qphone.chart' else ['-r']),15)
    match=re.fullmatch(r'Success: created install session \[(\d+)\]',created.strip())
    require(match and report['steps'][-1].get('exit')==0,'验收安装会话创建失败')
    sid=attempt['sessionId']=match[1]
    self.save()
    written=self.execute('write',self.agent+['cmd','package','install-write',sid,'base',remote],25)
    if not written.startswith('Success') or report['steps'][-1].get('exit')!=0:
     self.execute('abandon',self.agent+['cmd','package','install-abandon',sid],6)
     raise RuntimeError('验收安装会话写入失败')
    self.save()
    result=attempt['outcome']=self.commit(attempt)
    if result!='success':
     self.m['result']['warnings'].append('验收安装第 %d 次提交异常 %s'%(number,result))
     self.snapshot(attempt,'commitFailure')
     require(result in ('timeout','INSTALL_FAILED_VERIFICATION_TIMEOUT','DeadObjectException','RemoteException'),
             '验收安装未通过 '+result)
    if self.reconcile(attempt):
     report['state']='verified'
     return
    require(number==1 and time.monotonic()+35<self.deadline,'验收应用安装未完成，已达重试或时间上限')
    # Revalidate ownership and state immediately before re-submission.
    owned(m)
    require(self.snapshot(attempt,'beforeRetry')['session']=='idle' and not attempt.get('blocked'),
            '验收安装会话状态变化，取消重试')
    state=self.status()
    if state=='verified':
     report['state']='verified'
     return
    require(state=='absent','验收包状态变化，取消重试')
  except Exception as exc:
   report['state']='failed'
   report['error']=err(exc)
   if report['attempts'] and self.deadline>time.monotonic():
    self.snapshot(report['attempts'][-1],'beforeCleanup')
   raise
  finally:
   report['finished']=now()
   self.save()

def install(m):
 QAInstall(m).run()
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
 close_boot(m)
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
   k,v=s[2:].split('=',1);data[k]=v[:1024] if k=='graphics' else v[:96]
  if s.startswith('B '):m['battery'].add(tuple(map(int,s[2:].split())))
  if s.startswith('ACC '):data['acc']=s[4:]
  if s=='DONE':data['done']=True
def graphics_stats(m,package):
 # Package counters can outlive contexts. Never infer the WebGL backend from
 # them and never persist another application's name, PID, maps or log lines.
 require(package in ('test.qphone.chart','test.qphone.qa','com.android.chrome'),'图形统计目标异常')
 fields={'createdGlesContext','createdVulkanDevice','angleInUse'}
 report={'scope':'package','available':False}
 try:
  owned(m)
  # Use Android's service environment. Direct container exec can return no GPU dump.
  raw=agent(m,'dumpsys','-t','4','gpu','--gpustats',timeout=7)
  active=False
  for line in raw.splitlines():
   k,sep,v=line.partition('=')
   k=k.strip();v=v.strip()
   if k=='appPackageName':active=(v==package)
   elif active and sep and k in fields and v in ('0','1'):
    report[k]=bool(int(v))
    report['available']=True
  tree=cmd(m,'ps','-A','-o','PID,PPID,NAME',timeout=6)
  rows=[s.split() for s in tree.splitlines() if len(s.split())==3]
  parents={pid for pid,_,name in rows if name in ('zygote64','zygote')}
  procs=[(pid,ppid) for pid,ppid,name in rows if name==package and pid.isdecimal()]
  if len(procs)==1 and parents:
   report['zygoteParent']=procs[0][1] in parents
 except Exception:
  report['incomplete']=True
 return report

def plain_result(r,sample,profile):
 require(type(sample) is dict,'普通 APK 未返回有效样本')
 for field,slot,label in [('first','plainGraphics','普通 APK 首次'),('recreated','recreatedGraphics','普通 APK 重建上下文')]:
  graphics_result(r,json.dumps(sample.get(field)),profile,slot,label)
 first=r['plainGraphics'];second=r['recreatedGraphics']
 if first['state']==second['state']=='passed':
  stable=all(first[x]==second[x] for x in ('renderer','version','maxTexture','pixels','different','changed','errors','control'))
  first['stable']=stable
  check(r,'普通 APK 上下文重建前后指标一致',stable,True)
  if not stable:first.update(state='failed',reason='重建后指标改变')

def prepare_chart(m):
 # Install once on a clean launcher. Reuse only on this owned disposable
 # phone and verify the signed file again after every graphics-mode reboot.
 p=owned(m)
 require(targets(p) and p['status']=='running','普通 APK 需要运行中的商店版')
 ins=QAInstall(m,plain=True)
 require(ins.status()=='absent','已有同名普通 APK，未覆盖')
 require(cmd(m,'sh','-c','test ! -e /data/local/tmp/Q1Chart.apk && echo free')=='free','普通 APK 临时文件已存在')
 ins.run()
 require(ins.status()=='verified','普通 APK 安装后核对失败')
 m['chartOwner']=m['id']
 m['chartInstaller']=ins
 if cmd(m,'sha256sum',ins.remote).split()[:1]==[ins.expected]:
  cmd(m,'rm','-f',ins.remote)
 require(cmd(m,'sh','-c','test ! -e /data/local/tmp/Q1Chart.apk && echo free')=='free','普通 APK 临时文件清理失败')

def plain_graphics(m):
 r=m['result']
 app='test.qphone.chart'
 tmp='/data/local/tmp/Q1Chart.apk'
 attempted=False
 start=time.monotonic()
 r['plainGraphics']={'state':'failed'}
 try:
  p=owned(m)
  require(targets(p) and p['status']=='running','只支持运行中的安卓 15/16 商店版')
  live_services(m,'普通 APK 启动前')
  if globals().get('compare_gpu'):
   require(m.get('chartOwner')==m['id'],'普通 APK 安装归属未核实')
   install=m['chartInstaller']
   install.deadline=time.monotonic()+60
   require(install.status()=='verified','重启后普通 APK 安装包不符')
   attempted=m.get('chartSuffix')=='-restored'
  else:
   install=QAInstall(m,plain=True)
   require(install.status()=='absent','已有同名普通 APK，未覆盖')
   require(cmd(m,'sh','-c','test ! -e /data/local/tmp/Q1Chart.apk && echo free')=='free','普通 APK 临时文件已存在')
   attempted=True
   install.run()
  owned(m)
  nonce=uuid.uuid4().hex
  text=agent(m,'am','start','-W','-n',app+'/.Chart','--es','k',nonce,timeout=40)
  require('Status: ok' in text,'普通 APK 未成功启动')
  for _ in range(30):
   lines=cmd(m,'logcat','-d','-v','raw','-s','Q1CHART:I','*:S',timeout=6).splitlines()
   record=next((s[len(nonce)+1:] for s in lines if s.startswith(nonce+' ')),None)
   if record is not None:break
   time.sleep(.4)
  require(record and not record.startswith('ERROR '),'普通 APK 建立或重建图形上下文失败')
  plain_result(r,json.loads(record),m['graphicsProfile'])
  r['plainGraphics']['system']=graphics_stats(m,app)
 except Exception as e:
  r['plainGraphics'].update(state='failed',reason=err(e))
  r['errors'].append('普通 APK · '+err(e))
 finally:
  row=r['plainGraphics']
  row['elapsedMs']=round((time.monotonic()-start)*1000)
  if attempted:
   row['clean']=False
   try:
    owned(m)
    install.deadline=time.monotonic()+60
    if install.status()=='verified':
     require('Success' in agent(m,'pm','uninstall',app,timeout=35),'普通 APK 卸载未确认')
    if cmd(m,'sha256sum',tmp).split()[:1]==[rep['chart']]:
     cmd(m,'rm','-f',tmp)
    row['clean']=(install.status()=='absent' and cmd(m,'sh','-c','test ! -e /data/local/tmp/Q1Chart.apk && echo free')=='free')
   finally:
    if not row['clean']:r['errors'].append('普通 APK 清理未确认')
  else:
   install_report=r.get('plainInstallation')
   if install_report and install_report['state']=='pending':install_report.update(state='skipped',error=row.get('reason','未安装'))

def standalone_graphics(m):
 # Run the standalone process under Android shell's numeric UID, never as root.
 r=m['result']
 start=time.monotonic()
 folder=None
 name='q1-gles-arm64'
 r['standaloneGraphics']=dict(state='failed')
 try:
  p=owned(m)
  require(targets(p) and p['status']=='running','仅支持运行中的安卓 15/16 商店版')
  expected=rep['standaloneSHA256']
  require(sha(name)==expected,'独立程序校验失败')
  tmp=cmd(m,'mktemp','-d','/data/local/tmp/q1-gfx-XXXXXXXX')
  require(re.fullmatch(r'/data/local/tmp/q1-gfx-[a-zA-Z0-9]{8}',tmp),'临时目录创建失败')
  folder=tmp
  path=folder+'/'+name
  target='pp-'+m['id']
  run('docker','cp',name,target+':'+path)
  require(cmd(m,'sha256sum',path).split()[:1]==[expected],'独立程序复制或校验失败')
  cmd(m,'chmod','0555',path)
  cmd(m,'chmod','0711',folder)
  owned(m)
  data=run('docker','exec','--user','2000:2000',target,path,timeout=20)
  require(data,'独立程序未正常退出或未返回结果')
  graphics_result(r,data,m['graphicsProfile'],'standaloneGraphics','独立程序')
 except Exception as e:
  reason=err(e)
  r['standaloneGraphics'].update(state='failed',reason=reason)
  r['errors'].append('独立程序 · '+reason)
 finally:
  row=r['standaloneGraphics']
  row['elapsedMs']=round((time.monotonic()-start)*1000)
  if folder:
   row['clean']=False
   try:
    owned(m)
    cmd(m,'rm','-f',path)
    cmd(m,'rmdir',folder)
    row['clean']=cmd(m,'sh','-c','test ! -e "$1" && echo clean','sh',folder)=='clean'
   finally:
    if not row['clean']:r['errors'].append('独立程序临时目录清理未确认')

def graphics_result(r,data,profile,key,label):
 gpu=profile.get('gpu') or {}
 expected=profile.get('gpuFamily') or gpu.get('renderer') or ''
 limit=(gpu.get('glParams') or {}).get('MAX_TEXTURE_SIZE')
 row=r[key]=dict(state='failed',declared=expected,declaredMaxTexture=limit,requestedGLES=2)
 try:sample=json.loads(data)
 except (ValueError,TypeError):sample=None
 if not isinstance(sample,dict):sample={}
 for field in ('renderer','version'):
  if isinstance(sample.get(field),str):row[field]=sample[field][:128]
 for field in ('pixels','different','errors','changed','control','maxTexture'):
  n=sample.get(field)
  if type(n) is int and 0<=n<=2147483647:row[field]=n
 ok=(row.get('pixels')==16384 and row.get('errors')==row.get('changed')==0 and
     row.get('control')==1 and row.get('maxTexture',0)>=128 and row.get('different',16385)<=16384
     and bool(row.get('renderer') and row.get('version')))
 if ok:
  row['state']='passed'
  if row['different']:r['warnings'].append(label+' GLES 标准色块存在 1 级色差，详见差异像素数')
  if type(limit) is int and limit>row['maxTexture']:
   r['warnings'].append(label+' GLES 纹理上限低于档案声明')
 else:
  stage=sample.get('failure')
  row['reason']=('EGL/GLES · '+stage if stage in ('initialize','config','context','surface','query','readback')
                 else '未返回有效数据' if not sample else '标准图、重绘或对照异常')
 check(r,label+' GLES 标准图、重绘和单像素对照',row['state'],'passed')
 if key=='nativeGraphics' and ok:
  value=sample.get('driverGrid')
  grid={k:v for k,v in value.items() if k in ('detected','unexpected','repeat','residual') and type(v) is int and 0<=v<=65536} if type(value) is dict else {}
  expected_grid=dict(detected=256,unexpected=0,repeat=0,residual=0)
  if r.get('boardDriver') is not None:
   driver=r['boardDriver']
   native=grid==dict(detected=0,unexpected=256,repeat=0,residual=0)
   match=board_renderer_matches(driver['family'],row['renderer'])
   state='not-applicable' if native and match and driver['verified'] else 'failed'
   check(r,'板载 GPU 路径、无转接库及重复绘图一致',state,'not-applicable')
  elif grid==expected_grid:
   state='passed'
  elif not gpu.get('renderer') and grid==dict(detected=0,unexpected=256,repeat=0,residual=0):
   state='unavailable'
   r['warnings'].append('机型未提供应用渲染器，未验证转接库校准')
  else:
   state='failed'
  row['driverGrid']=dict(grid,state=state)
  if state!='unavailable' and 'boardDriver' not in r:
   check(r,'已安装 APK 转接库开关、重绘与恢复',state,'passed')

def native_graphics(r,data,profile,surface):
 graphics_result(r,data,profile,'nativeGraphics','已安装 APK')
 row=r['nativeGraphics']
 expected=row['declared']
 match=re.search(r'GLES:\s*[^,\n]+,\s*([^,\n]+),\s*OpenGL ES\s+(\d+\.\d+)',surface)
 if match:
  board=match[1].strip()
  row.update(systemRenderer=board,systemGLES=match[2])
  def family(name):
   return re.sub(r'[^a-z0-9]','',re.sub(r'\s+M[CP]\d+$','',name.replace('(TM)',''),flags=re.I).lower())
  if expected and family(expected)!=family(board):
   r['warnings'].append('档案 GPU 与系统合成器不同，按实际能力验收')
 else:r['warnings'].append('系统合成器 GPU 未核实')

def board_family(source):
 try:
  words=source.read_text().split()
 except (OSError,UnicodeError):
  words=[]
 def usable(name):
  return isinstance(name,str) and bool(re.search(r'\d',name)) and name.lower()!='software'
 if words and usable(words[0]):return words[0]
 family=(api('/host').get('gpuFamily') or '').strip()
 require(usable(family),'板载 GPU 型号证据不足')
 return family

def board_renderer_matches(family,renderer):
 return bool(family and re.search(r'(?<![a-z0-9])'+re.escape(family)+r'(?![a-z0-9])',renderer,re.I))

def native_check(m):
 r=m['result'];d=m['logs'];p=owned(m)
 r.pop('boardDriver',None)
 if p.get('boardGpu'):
  require(targets(p) and p['status']=='running','无法确认商店版图形状态')
  mounts=run('docker','inspect','--format','{{range .Mounts}}{{println .Destination}}{{end}}','pp-'+m['id'])
  override=any(re.match(r'^/vendor/lib(?:64)?/(?:egl/|hw/(?:vulkan[.]|[.]vkreal))',x) for x in mounts.splitlines())
  source=P('/sys/class/misc/mali0/device/gpuinfo')
  family=board_family(source)
  r['boardDriver']=dict(family=family,verified=bool(mounts and not override and family and family!='software'))
 native_graphics(r,d.get('graphics'),m['graphicsProfile'],agent(m,'sh','-c','dumpsys SurfaceFlinger | grep -m1 GLES:',timeout=12))
 r['nativeGraphics']['system']=graphics_stats(m,pkg)
def result(m):
 r=m['result'];d=m['logs'];p=owned(m)
 native_check(m)
 i=d['info']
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
 # A fresh sample can still be "checking" during a GMS module reload.
 # Pair it with stable live processes and retain failures from the whole boot.
 q=live_services(m,'应用采样后',refresh=True)
 health(q,r,'应用采样后 ')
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
 require(len(ps)>=max(2,len(batch)),'空闲且检查通过的网络节点不足')
 if mode=='six':
  require(len(batch)==6 and pressure()['freeMiB']>=16384 and shutil.disk_usage(root).free>=32*1024**3,'六机回归资源不足')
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
   r['profileSHA256']=source_hash(m)
   r['profileSource']='builtin' if m['builtin'] else 'local'
   r['crossVersion']=not m['native']
   r.update(gpuModes=m['gpuModes'],initialGpu='board' if m['boardGpu'] else 'default')
   if m['boardGpu']:r['warnings'].append('该档案仅支持板载 GPU，默认模式不适用')
   if not m['native']:r['warnings'].append('跨版本档案，按实际运行版本验收')
   if mode=='startup':
    require(all(x['profileSHA256']==r['profileSHA256'] for x in rep['rows'] if x['os']==v),'对照档案发生变化')
   r['image']=m['image']=run('docker','image','inspect','--format','{{.Id}}',sys.argv[3 if v==15 else 4])
   require(m['image'].startswith('sha256:'),'镜像不可用')
   m['name']='R6QA-'+key+'-'+str(v)+'-'+str(len(records)+1 if mode=='six' else idx)
   body=dict(modelId=m['model'],name=m['name'],androidVersion=v,gapps=True,boardGpu=m['boardGpu'],proxyId=x['id'])
   intent=reserve(records,m)
   got=api('/phones',body);m['id']=got['id']
   require(re.fullmatch('[0-9a-f]{12}',m['id']) and all(z['id']!=m['id'] for z in base),'临时 ID 异常')
   intent['id']=m['id']
   intent['priorTrash']=[n for n in intent['priorTrash'] if n.startswith(m['id']+'-')]
   write('owned.json',records)
   require(owned(m).get('boardGpu',False)==m['boardGpu'],'新建后图形模式不符')
  def failed():return any(m['result']['errors'] for m in ms)
  if mode in ('startup','six'):
   save('第 %d 组 · '%idx+scenario)
   if scenario in ('错峰','反向错峰'):
    pair(boot,ms[:1])
    if ms[0]['result']['errors']:return
    save('第 %d 组 · 错峰启动安卓 %d'%(idx,ms[1]['os']))
    pair(boot,ms[1:])
   else:pair(boot,ms)
   for m in ms:check(m['result'],'来源档案未变',source_hash(m)==m['result']['profileSHA256'],True)
   return
  save('第 %d 组 · 首次开机'%idx)
  pair(boot,ms)
  if failed():return
  def test_apps():
   stages=[('安装验收应用',install),('二次开机',reboot)]
   if compare_gpu:stages.append(('安装普通 APK',prepare_chart))
   for stage,fn in stages+[('应用采样',launch)]:
    save('第 %d 组 · '%idx+stage)
    if fn in (install,launch):
     pair(lambda m:live_services(m,stage+'前'),ms)
     if failed():return
    pair(fn,ms)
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
  # APK installation, permissions and sampling do not decide the other verdicts.
  test_apps()
  for m in ms:
   if 'nativeGraphics' not in m['result']:
    m['result']['nativeGraphics']=dict(state='skipped',reason='应用采样未完成')
  save('第 %d 组 · 独立程序 GLES'%idx)
  pair(standalone_graphics,ms)
  save('第 %d 组 · 普通 APK 首次绘制和重建上下文'%idx)
  eligible=[m for m in ms if not compare_gpu or m.get('chartOwner')==m['id']]
  for m in ms:
   if compare_gpu and m.get('chartOwner')!=m['id']:
    m['result']['plainGraphics']=dict(state='skipped',reason='安装阶段未完成')
  if eligible:pair(plain_graphics,eligible)
  if mode in ('full','newest'):
   save('第 %d 组 · Chrome 和本地 WebGL'%idx)
   def browser(m):
    live_services(m,'浏览器启动前')
    if compare_gpu:m['external_probe']=gpu_compare.external
    try:web_qa(m)
    finally:
     if 'browser' in m['result']:m['result']['browser']['system']=graphics_stats(m,'com.android.chrome')
   pair(browser,ms)
   if compare_gpu and not failed():
    gpu_compare.compare(ms,idx,globals(),browser)
  for m in ms:check(m['result'],'来源档案未变',source_hash(m)==m['result']['profileSHA256'],True)
 finally:
  try:save('第 %d 组 · 清理临时实例'%idx)
  except OSError:rep['errors'].append('写入中间报告失败')
  try:
   pair(close_boot,ms)
   pair(finish_watch,ms)
   board.close()
   if records:pair(evidence,[m for m in ms if 'id' in m])
  finally:rep['clean']=clear(records)
  require(rep['clean'],'临时实例清理未完成')
try:
 if mode=='quick':
  candidates=[p for p in phones() if targets(p) and p['status']=='running']
  require(candidates,'当前没有运行中的 15/16 商店版')
  for p in candidates:quick(p)
  rep['clean']=True
 else:
  if mode in ('standard','full','newest'):
   rep['apk']=sha('q1check.apk')
   rep['chart']=sha('chart.apk')
   rep['standaloneSHA256']=sha('q1-gles-arm64')
  if mode in ('full','newest') and 'web_qa' not in globals():
   # Direct runs from the source tree. The agent embeds this module in memory.
   import runpy
   probe=runpy.run_path(str(P(__file__).resolve().with_name('web_qa.py')))
   probe['web_qa'].__globals__.update({k:globals()[k] for k in ('owned','agent','api','run','require','clean','root','out','err')})
   web_qa=probe['web_qa']
  catalog=api('/models')
  require(all('q1GpuModes' in j for j in catalog),'缺少当前管家的机型图形能力')
  selected=select(catalog)
  if mode=='six':
   perform([m for batch in selected for m in batch],1,'双版各三台并发')
  elif mode=='startup':
   a,b=selected[0]
   for idx,(name,batch) in enumerate([('并发一',[a,b]),('单开 15',[a]),('单开 16',[b]),('错峰',[a,b]),('反向错峰',[b,a]),('并发二',[b,a])],1):
    perform(batch,idx,name)
  else:
   if gpu_group:rep['gpuRetryGroup']=gpu_group
   for idx,batch in enumerate(selected,1):
    if gpu_group and idx!=gpu_group:continue
    perform(batch,idx)
    # A failed graphics pair stays failed. Continue only after perform()
    # confirms cleanup, so the other profiles still get independent coverage.
    if not compare_gpu and any(r['errors'] for r in rep['rows']):break
   if compare_gpu and not any(r['errors'] for r in rep['rows']):gpu_compare.verify(rep,out)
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
