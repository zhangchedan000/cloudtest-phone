import ast,json,tempfile,threading,unittest,pathlib,time,re,os
P=pathlib.Path
source=P(__file__).resolve().parents[1]/'q1-runner.py'
for node in ast.parse(source.read_text(encoding='utf-8')).body:
 if isinstance(node,(ast.FunctionDef,ast.ClassDef)):
  exec(compile(ast.Module(body=[node],type_ignores=[]),'q1-runner.py','exec'))
event='1797564749.502   339  1249 I am_anr  : [0,731,test.qphone.qa,0,Input dispatching timed out, token=private]'
trace='----- pid 731 at 2026-12-18 -----\nCmd line: test.qphone.qa\n"main" prio=5 tid=1 Native\n  | tid=731\n  at test.qphone.qa.Main.onCreate(Main.java:9)\n\n"worker" daemon\n  at Other.x()\n'
class Diagnostics(unittest.TestCase):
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
     return 'boot=1\n'+event+'\nQ1_SCAN_OK'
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
   cmd=lambda *a,**kw:'boot=0\nQ1_SCAN_OK'
   w=m['watch']=Watch(m,time.monotonic());w.thread.start()
   self.assertTrue(w.scan())
   self.assertIn('firstLogScan',read(out/w.d['file'])['stages'])
   self.assertNotIn('android',w.d['stages'])
   owned=lambda _:dict(status='running',gmsInit={'boot':'now'})
   cmd=lambda *a,**kw:'boot=1\nQ1_SCAN_OK'
   finish_watch(m);board.close()
   self.assertEqual(w.d['run'],'now')
   self.assertIn('android',w.d['stages'])
   self.assertFalse(r['errors'])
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
   self.assertEqual([[m['model'] for m in row] for row in select()],[['base15','base16'],['future15','future16']])


if __name__=='__main__':unittest.main()
