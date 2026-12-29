import ast,json,tempfile,threading,unittest,pathlib,time,re,os
P=pathlib.Path
source=P(__file__).resolve().parents[1]/'q1-runner.py'
for node in ast.parse(source.read_text(encoding='utf-8')).body:
 if isinstance(node,(ast.FunctionDef,ast.ClassDef)):
  exec(compile(ast.Module(body=[node],type_ignores=[]),'q1-runner.py','exec'))
event='1797564749.502   339  1249 I am_anr  : [0,731,test.qphone.qa,0,Input dispatching timed out, token=private]'
trace='----- pid 731 at 2026-12-18 -----\nCmd line: test.qphone.qa\n"main" prio=5 tid=1 Native\n  | tid=731\n  at test.qphone.qa.Main.onCreate(Main.java:9)\n\n"worker" daemon\n  at Other.x()\n'
class Diagnostics(unittest.TestCase):
 def test_plain_recreation(self):
  sample=dict(renderer='test',version='OpenGL ES 3.2',pixels=16384,different=0,errors=0,changed=0,control=1,maxTexture=8192)
  for variant in ('same','different','missing'):
   r=dict(checks=[],errors=[],warnings=[])
   second={'same':sample,'different':dict(sample,maxTexture=4096),'missing':None}[variant]
   plain_result(r,dict(first=sample,recreated=second),{'gpu':{'renderer':'test'}})
   self.assertEqual(bool(r['errors']),variant!='same')
   self.assertEqual(r['plainGraphics'].get('stable',False),variant=='same')
   self.assertEqual(r['recreatedGraphics']['state']=='failed',variant=='missing')

 def test_package_stats(self):
  from unittest.mock import patch
  raw='appPackageName = test.qphone.chart\ncreatedGlesContext = 1\nappPackageName = other\ncreatedVulkanDevice = 1'
  def fake(m,name,*a,**kw):
   return raw if name=='dumpsys' else '120 1 zygote64\n256 120 test.qphone.chart'
  with patch.dict(globals(),dict(owned=lambda m:None,cmd=fake,agent=fake)):
   result=graphics_stats({},'test.qphone.chart')
   self.assertEqual(result,dict(scope='package',available=True,createdGlesContext=True,zygoteParent=True))

 def test_three_graphics_paths(self):
  sample=dict(driverGrid=dict(detected=256,unexpected=0,repeat=0,residual=0),renderer='test',version='OpenGL ES 3.2',pixels=16384,different=0,errors=0,changed=0,control=1,maxTexture=8192)
  for fail in ('standaloneGraphics','nativeGraphics',None):
   r=dict(checks=[],errors=[],warnings=[],browser={'state':'passed'})
   profile={'gpu':{'renderer':'new-model','glParams':{'MAX_TEXTURE_SIZE':4096}}}
   graphics_result(r,json.dumps({'failure':'context'} if fail=='standaloneGraphics' else sample),profile,'standaloneGraphics','独立程序')
   native_graphics(r,None if fail=='nativeGraphics' else json.dumps(sample),profile,'GLES: ARM, new-model, OpenGL ES 3.2')
   for k in ('standaloneGraphics','nativeGraphics','browser'):
    self.assertEqual(r[k]['state'],'failed' if fail==k else 'passed')
   self.assertEqual(len(r['errors']),int(bool(fail)))
   self.assertEqual(r['standaloneGraphics']['declared'],'new-model')
   self.assertEqual(r['nativeGraphics']['declaredMaxTexture'],4096)

 def test_grid_is_not_a_drawing_verdict(self):
  for bad in ('missing','detected','repeat','unexpected','residual','boolean','good','unsupported'):
   grid=dict(detected=256,unexpected=0,repeat=0,residual=0)
   if bad in grid:grid[bad]=1
   if bad=='boolean':grid['repeat']=False
   if bad=='unsupported':grid.update(detected=0,unexpected=256)
   a=dict(renderer='new',version='OpenGL ES 3.2',pixels=16384,different=0,errors=0,changed=0,control=1,maxTexture=4096)
   if bad!='missing':a['driverGrid']=grid
   r=dict(checks=[],warnings=[],errors=[])
   native_graphics(r,json.dumps(a),{} if bad=='unsupported' else {'gpu':{'renderer':'new'}},'')
   self.assertEqual(r['nativeGraphics']['state'],'passed')
   self.assertEqual(r['nativeGraphics']['driverGrid']['state'],{'good':'passed','unsupported':'unavailable'}.get(bad,'failed'))
   self.assertEqual(bool(r['errors']),bad not in ('good','unsupported'))

 def test_board_grid_requires_independent_confirmation(self):
  for version in (15,16):
   for case in ('valid','default','mount','family','renderer','missing','detected','unexpected','repeat','residual','bool','drawing'):
    with self.subTest(version=version,case=case):
     r=dict(os=version,checks=[],warnings=[],errors=[])
     if case!='default':
      r['boardDriver']=dict(family='' if case=='family' else 'Mali-G610',verified=case!='mount')
     grid=dict(detected=0,unexpected=256,repeat=0,residual=0)
     if case in grid:grid[case]=1
     if case=='bool':grid['repeat']=False
     a=dict(renderer='other' if case=='renderer' else 'Mali-G610',version='OpenGL ES 3.2',
            pixels=16384,different=0,errors=int(case=='drawing'),changed=0,control=1,maxTexture=4096)
     if case!='missing':a['driverGrid']=grid
     native_graphics(r,json.dumps(a),{'gpu':{'renderer':'imported'}},'')
     self.assertEqual(bool(r['errors']),case!='valid')
     if case!='drawing':
      self.assertEqual(r['nativeGraphics']['driverGrid']['state'],'not-applicable' if case=='valid' else 'failed')

 def test_standalone_guards(self):
  from unittest.mock import patch,Mock
  for version,gapps,path in [(15,False,''),(14,True,''),(16,True,'/data/local/tmp/other'),(15,True,'/data/local/tmp/q1-gfx-abcdefgh')]:
   phone=dict(androidVersion=version,gapps=gapps,status='running')
   r=dict(checks=[],errors=[],warnings=[])
   fake=Mock(return_value=path)
   with patch.dict(globals(),dict(owned=lambda m:phone,cmd=fake,run=Mock(return_value=''),sha=lambda name:'sha',rep={'standaloneSHA256':'sha'})):
    standalone_graphics(dict(id='a'*12,result=r))
   self.assertEqual(r['standaloneGraphics']['state'],'failed')
   self.assertTrue(r['errors'])
   if not path:fake.assert_not_called()
   elif path.endswith('other'):self.assertEqual(fake.call_count,1)
   else:self.assertTrue(any(call.args[1]=='rmdir' for call in fake.mock_calls))

 def test_new_profile_graphics_both_versions(self):
  from unittest.mock import patch
  with tempfile.TemporaryDirectory() as temp,patch.dict(globals(),dict(folder=P(temp),mode='full',rep={'warnings':[]})):
   profile=dict(id='future-xyz',androidVersions=[15],local=True,gpuFamily='test-future',gpu={'glParams':{'MAX_TEXTURE_SIZE':8192}})
   (P(temp)/'future-xyz.json').write_text(json.dumps(profile))
   catalog=[profile,dict(id='legacy',androidVersions=[15,16],cameras=[{}])]
   rows=[x for group in select(catalog) for x in group if x['model']==profile['id']]
   self.assertEqual({x['os'] for x in rows},{15,16})
   for x in rows:self.assertEqual(x['graphicsProfile'],{k:profile[k] for k in ('gpu','gpuFamily')})

 def test_gles_profile_independent_of_browser(self):
  for variant in ['normal','missing','wrong','misread','repeat','control']:
   r=dict(checks=[],errors=[],warnings=[])
   prof=dict(gpuFamily='Mali-test',gpu=dict(glParams=dict(MAX_TEXTURE_SIZE=16384)))
   a=dict(driverGrid=dict(detected=256,unexpected=0,repeat=0,residual=0),renderer='test',version='OpenGL ES 3.2',pixels=16384,different=214,errors=0,changed=0,control=1,maxTexture=8192)
   if variant=='wrong':a['pixels']=16383
   if variant=='misread':a['errors']=1
   if variant=='repeat':a['changed']=True
   if variant=='control':a['control']=0
   native_graphics(r,None if variant=='missing' else json.dumps(a),prof,'GLES: ARM, Mali-G610, OpenGL ES 3.2 xyz')
   self.assertEqual(r['nativeGraphics']['systemRenderer'],'Mali-G610')
   self.assertEqual(r['nativeGraphics']['state']=='passed',variant=='normal')
   self.assertEqual(bool(r['errors']),variant!='normal')
   if variant=='normal':
    self.assertEqual(r['nativeGraphics']['different'],214)
    self.assertTrue(any('纹理上限' in w for w in r['warnings']))

 def test_install_confirmation_phase(self):
  from unittest.mock import patch
  phase='安装验收应用'
  sample={'state':'pending','snapshots':[{'verification':['confirmation']}]}
  files={'qa-install.json':sample,'result.json':{'phase':phase,'rows':[]}}
  with patch.dict(globals(),rep={'phase':phase},out=P('.'),read=lambda p:files[str(p)],
                  write=lambda p,v:files.update({str(p):dict(v)})):
   install_progress([dict(name='qa',os=15)],phase)
   self.assertIn('安卓 15',files['latest.json']['phase'])
   sample['state']='verified'
   install_progress([dict(name='qa',os=15)],phase)
   self.assertEqual(files['latest.json']['phase'],phase)
 def test_live_gate_after_update(self):
  from unittest.mock import patch
  clock=[0]
  states=iter(['complete','complete','waiting','complete','complete','complete','complete'])
  samples=iter(['5|7','|7','6|7','6|7','6|9','6|9','6|9'])
  def phone(m):return dict(status='running',gmsInit=dict(boot='a',state=next(states)),net={'boot':'a'},storeHealth={'checkedAt':time.time(),'state':'ok','pids':{'com.google.android.gms':'6'}})
  def pause(t):clock[0]+=t
  m={'result':{}}
  with patch.dict(globals(),owned=phone,agent=lambda *a,**kw:next(samples)), patch.object(time,'sleep',pause),patch.object(time,'monotonic',lambda:clock[0]):
   live_services(m,'应用采样')
  self.assertEqual(m['result']['serviceChecks'],[dict(stage='应用采样',seconds=12)])
 def test_live_gate_stale_health_pid(self):
  from unittest.mock import patch
  clock=[0]; calls=[]
  def phone(m):
   return dict(status='running',gmsInit=dict(boot='a',state='complete'),net={'boot':'a'},storeHealth={'checkedAt':time.time(),'state':'ok','pids':{'com.google.android.gms':'9' if calls else '8'}})
  def pause(t):clock[0]+=t
  m={'result':{}}
  with patch.dict(globals(),owned=phone,agent=lambda *a,**kw:'9|42',action=lambda m,k:calls.append(k)),patch.object(time,'sleep',pause),patch.object(time,'monotonic',lambda:clock[0]):
   live_services(m,'应用采样')
  self.assertEqual(calls,['health-check'])
  self.assertEqual(m['result']['serviceChecks'][0]['seconds'],6)
 def test_live_gate_timeout(self):
  from unittest.mock import patch
  clock=[0]
  def pause(t):clock[0]+=t
  def phone(m):return dict(status='running',gmsInit=dict(boot='a',state='complete'))
  with patch.dict(globals(),owned=phone,agent=lambda *a,**kw:'|42'),patch.object(time,'sleep',pause),patch.object(time,'monotonic',lambda:clock[0]):
   with self.assertRaisesRegex(RuntimeError,'未恢复'):
    live_services({'result':{}},'安装前')
 def test_live_rejects_error_or_missing(self):
  from unittest.mock import patch
  for state in ('error',None,'unknown','notice'):
   clock=[0]
   h=dict(state=state,pids={'com.google.android.gms':'9'},anr=int(state=='notice'))
   p=dict(status='running',gmsInit=dict(boot='a',state='complete'),storeHealth=h)
   m={'result':{}}
   def pause(t):clock[0]+=t
   with patch.dict(globals(),owned=lambda m:p,agent=lambda *a,**kw:'9|42',action=lambda *a:None),patch.object(time,'sleep',pause),patch.object(time,'monotonic',lambda:clock[0]):
    with self.assertRaises(RuntimeError):live_services(m,'应用采样')
    self.assertNotIn('serviceChecks',m['result'])
    if state=='error':self.assertIn('errorStage',m['result']['bootPeaks']['a'])
 def test_post_sample_waits_for_same_boot_reload(self):
  from unittest.mock import patch
  for case in ('recovered','anr','reboot','stalled'):
   clock=[0]
   m=dict(activeBoot='a',result=dict(boots=[{'run':'a'}]))
   def phone(m):
    reload=2<=clock[0]<6 or case=='stalled'
    return dict(status='running',net=dict(boot='a'),
      gmsInit=dict(boot='b' if case=='reboot' and reload else 'a',state='waiting' if reload else 'complete'),
      storeHealth=dict(checkedAt=time.time(),samples=4+clock[0]//2,state='checking' if reload else 'notice',
         pids={'com.google.android.gms':'9'},googleRestarts=int(clock[0]>=2),googleReloads=int(clock[0]>=6),
         anr=int(case=='anr' and reload)))
   def pause(t):clock[0]+=t
   with patch.dict(globals(),owned=phone,agent=lambda *a,**kw:'9|42',action=lambda *a:None),patch.object(time,'sleep',pause),patch.object(time,'monotonic',lambda:clock[0]):
    if case=='recovered':
     self.assertEqual(live_services(m,'应用采样后',refresh=True)['gmsInit']['state'],'complete')
     self.assertGreaterEqual(clock[0],10)
     self.assertEqual(m['result']['bootPeaks']['a']['googleReloads'],1)
    else:
     with self.assertRaises(RuntimeError):live_services(m,'应用采样后',refresh=True)
 def test_late_recovery_saved_per_boot(self):
  from unittest.mock import patch
  clock=[0]
  r=dict(boots=[],warnings=[],errors=[],checks=[])
  m={'result':r}
  def pause(t):clock[0]+=t
  def phone(m):
   return dict(status='running',gmsInit=dict(boot=boot,state='complete'),net=dict(boot=boot,ok=True,https=True,validated=True),
     hardwareCheck={'state':'ok'},storeHealth=dict(checkedAt=time.time(),state='ok',pids={'com.google.android.gms':'9'},samples=len(calls)+1,
     googleRestarts=int(bool(calls)),googleReloads=int(bool(calls)),crashes=0,anr=0,fatal=0,restarts=0))
  for boot in ['a','b']:
   calls=[]
   r['boots'].append({'run':boot})
   with patch.dict(globals(),owned=phone,agent=lambda *a,**kw:'9|42',action=lambda m,k:calls.append(k)),patch.object(time,'sleep',pause),patch.object(time,'monotonic',lambda:clock[0]):
    close_boot(m)
   self.assertEqual(r['bootPeaks'][boot]['googleReloads'],1)
  self.assertEqual([x['boot'] for x in r['bootHealth']],['a','b'])
  self.assertFalse(r['errors'])
 def test_early_fault_boot_switch_and_bad_clock(self):
  from unittest.mock import patch
  for case in ('fatal','error','switch','missing','stale','future','net','normal'):
   clock=[0]; calls=[]
   def pause(t):clock[0]+=t
   def phone(m):
    calls.append(1)
    if len(calls)==1:return dict(status='stopped')
    ident='changed' if case=='switch' and len(calls)>=4 else 'a'
    h=dict(samples=len(calls)-1,state='ok',pids={'com.google.android.gms':'9'},checkedAt=1000,crashes=0,anr=0,fatal=0,restarts=0)
    if len(calls)==2 and case=='fatal':h['fatal']=1
    if len(calls)==2 and case=='error':h['state']='error'
    if case=='missing':del h['checkedAt']
    if case=='stale':h['checkedAt']=900
    if case=='future':h['checkedAt']=1100
    return dict(status='running',settings={'state':'applied'},hardwareCheck={'state':'ok'},net=dict(boot='old' if case=='net' else ident,ok=True,validated=True,https=True),gmsInit=dict(boot=ident,state='complete'),storeHealth=h)
   class FakeWatch:
    def __init__(self,*args):self.d={};self.thread=self
    def start(self):pass
    def persist(self):pass
    def mark(self,*a):pass
   def sample(m,*a,**k):return 'package:base' if a[0]=='pm' else '9|42'
   m=dict(id='a',image='img',os=15,result=dict(errors=[],warnings=[],checks=[],boots=[]))
   with patch.dict(globals(),Watch=FakeWatch,owned=phone,agent=sample,action=lambda *a,**kw:None,run=lambda *a:'img',cmd=lambda *a:'15',mode='full'),patch.object(time,'time',lambda:1000),patch.object(time,'monotonic',lambda:clock[0]),patch.object(time,'sleep',pause):
    if case=='normal':
     boot(m);close_boot(m)
     self.assertFalse(m['result']['errors'])
     self.assertEqual(m['watch'].d['run'],'a')
    else:
     with self.assertRaises(RuntimeError,msg=case):boot(m)
     if case=='fatal':self.assertEqual(m['result']['bootPeaks']['a']['fatal'],1)
 def test_incomplete_health_still_keeps_failures(self):
  r=dict(checks=[],warnings=[],errors=[],boots=[{'run':'old'}])
  health(dict(gmsInit={'boot':'new'}),r,'')
  self.assertIn('本轮健康采样有效',r['errors'])
  self.assertIn('联网',r['errors'])
  self.assertIn('设备自检',r['errors'])
 def test_events(self):
  e=decode_event(event)
  self.assertEqual(e['pid'],731)
  self.assertNotIn('private',json.dumps(e))
  self.assertIn('Input dispatching',e['reason'])
  self.assertEqual(decode_event(event.replace('am_anr','am_crash'))['kind'],'am_crash')
  self.assertIsNone(decode_event('am_anr: wrong'))
  self.assertNotIn('abc@',sanitize('abc@qa.com'))
 def test_trace(self):
  e=decode_event(event)
  self.assertEqual(frames(trace,e),['at test.qphone.qa.Main.onCreate(Main.java:9)'])
  for bad in ('731','test.qphone.qa'):
   self.assertEqual(frames(trace.replace(bad,'other'),e),[])
 @unittest.skipUnless(P('/proc/stat').exists(), 'requires Linux procfs')
 def test_load(self):
  a=pressure();time.sleep(.1);b=pressure()
  self.assertGreater(interval(a,b,.1)['freeMiB'],0)
 def test_lifetime(self):
  global out,cmd,owned,rep,agent
  rep={'warnings':[]}
  for v in (15,16):
   with tempfile.TemporaryDirectory(dir='.') as td:
    out=P(td)
    board=Board(1)
    r=dict(profileSHA256='abc',errors=[],warnings=[])
    m=dict(board=board,name='qa',model='new-profile-'+str(v),image='image',result=r,os=v)
    owned=lambda _:dict(status='running',gmsInit=dict(boot='a'))
    def fake(m,*args,**kw):
     if 'stat -c' in args[2]:return trace
     if 'lastanr' in args[2]:return 'ANR in test.qphone.qa\nPID: 731\nReason: Input timeout\n'
     return 'boot=1\n'+event+'\nQ1_EVENTS_OK\nQ1_SCAN_OK'
    cmd=fake;agent=fake
    w=m['watch']=Watch(m,time.monotonic());w.thread.start()
    w.scan();w.scan()
    e=read(out/w.d['file'])['events'][0]
    self.assertTrue(e['main'])
    self.assertEqual(e['activityReason'],'Input timeout')
    finish_watch(m);finish_watch(m)
    self.assertEqual(len(w.d['events']),1)
    self.assertTrue(r['errors'])
    w=m['watch']=Watch(m,time.monotonic());w.thread.start()
    cmd=lambda *a,**k:''
    finish_watch(m)
    self.assertTrue(w.d['missing'])
    self.assertEqual(len(r['diagnostics']),2)
    self.assertEqual(len(list(out.glob('qa-boot*.json'))),2)
    board.close()
 def test_starting(self):
  global out,cmd,owned,rep,agent
  rep={'warnings':[]}
  with tempfile.TemporaryDirectory(dir='.') as td:
   out=P(td)
   board=Board(2)
   r=dict(profileSHA256='def',errors=[],warnings=[])
   m=dict(board=board,name='qa',model='new',image='image',result=r,os=16)
   owned=lambda _:dict(status='starting')
   cmd=lambda *a,**kw:'boot=0\nQ1_EVENTS_OK\nQ1_SCAN_OK'
   w=m['watch']=Watch(m,time.monotonic());w.thread.start()
   self.assertTrue(w.scan())
   self.assertIn('firstLogScan',read(out/w.d['file'])['stages'])
   self.assertNotIn('android',w.d['stages'])
   owned=lambda _:dict(status='running',gmsInit={'boot':'now'})
   cmd=lambda *a,**kw:'boot=1\nQ1_EVENTS_OK\nQ1_SCAN_OK'
   finish_watch(m);board.close()
   self.assertEqual(w.d['run'],'now')
   self.assertIn('android',w.d['stages'])
   self.assertFalse(r['errors'])
 def test_fatal_privacy_and_pid(self):
  raw='''100.001 30 31 E AndroidRuntime: FATAL EXCEPTION: token=secret
100.002 30 31 E AndroidRuntime: Process: bad.app, PID: 33
100.003 40 41 F libc    : Fatal signal 11 (SIGSEGV) in tid 41 (render), pid 40 (org.test:gpu)
100.004 30 31 E AndroidRuntime: Process: test.app, PID: 30'''
  self.assertEqual(fatal_events(raw,101),[])
  events=fatal_events(raw,100)
  self.assertEqual([e['process'] for e in events],['test.app','org.test:gpu'])
  self.assertEqual(events[1]['signal'],11)
  self.assertNotIn('secret',str(events))
  self.assertEqual(fatal_events(raw.rsplit('\n',1)[0],100)[0]['process'],'unknown')

 def test_fatal_only(self):
  from unittest.mock import patch
  for v in (15,16):
   for known in (True,False):
    with tempfile.TemporaryDirectory(dir='.') as td,patch.dict(globals(),dict(out=P(td),rep={'warnings':[]})):
     from types import SimpleNamespace
     board=SimpleNamespace(path=P('log'),elapsed=lambda:0,rows=[])
     r=dict(profileSHA256='x',errors=[],warnings=[],bootPeaks={'now':dict(fatal=1)})
     m=dict(board=board,name='qa',model='future',image='image',result=r,os=v)
     w=Watch(m,time.monotonic());w.thread.start()
     stamp=w.d['epoch']+1
     lines=f'{stamp:.3f} 90 91 E AndroidRuntime: FATAL EXCEPTION: main\n{stamp:.3f} 90 91 E AndroidRuntime: Process: test.app, PID: 90' if known else ''
     with patch.dict(globals(),dict(owned=lambda m:dict(status='running',gmsInit={'boot':'now'}),cmd=lambda *a,**kw:'boot=1\nQ1_EVENTS_OK\n'+lines+'\nQ1_SCAN_OK')):
      w.scan();w.scan();w.close()
     self.assertEqual(len(w.d['fatalEvents']),int(known))
     self.assertEqual(w.d['crashComplete'],known)
     self.assertTrue(r['errors'])

 def test_board_only_auto_selection(self):
  from unittest.mock import patch
  p=dict(id='future',q1Validation=dict(targets=[15,16]),q1GpuModes=['board'])
  with patch.dict(globals(),dict(mode='newest',rep={'warnings':[]},compare_gpu=False)):
   selected=select([p,dict(p,id='z',q1GpuModes=[])])[0]
   self.assertEqual([(m['os'],m['boardGpu']) for m in selected],[(15,True),(16,True)])
   self.assertFalse(select([dict(p,q1GpuModes=['default','board'])])[0][0]['boardGpu'])
  with patch.dict(globals(),dict(mode='full',rep={'warnings':[]},compare_gpu=True)):
   with self.assertRaises(RuntimeError):select([p])
   self.assertEqual(rep['gpuSkipped'][0]['modes'],['board'])

 def test_new_catalog(self):
  global folder,rep,mode
  mode='full';rep={'warnings':[]}
  with tempfile.TemporaryDirectory(dir='.') as td:
   folder=P(td)
   for version in (15,16):
    for name,versions,blocked in [('base',[version],[]),('future',[version],[]),('blocked',[version],['invalid']),('skip',[14],[])]:
     ident=name+str(version)
     p=folder/(ident+'.json')
     write(p,dict(id=ident,androidVersions=versions,q1Validation=dict(blocked=blocked),sensors=[dict(type=19)] if name=='base' else []))
     if name=='base':os.utime(p,(1,1))
   rows=select()
   self.assertTrue(any(not m['native'] for row in rows for m in row))
   self.assertTrue(all(not m['model'].startswith('blocked') for row in rows for m in row))
   self.assertTrue(all(m['model'].startswith('base') for m in rows[0]))
   self.assertTrue(any(m['model'].startswith('future') for row in rows for m in row))
   combined=select([dict(id='built',androidVersions=[14]),dict(id='new',androidVersions=[15,16])])
   self.assertTrue(all(any(m['builtin'] and not m['native'] and m['os']==v for row in combined for m in row) for v in (15,16)))


if __name__=='__main__':unittest.main()
