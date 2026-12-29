"""Isolated tests, no calls to live phone or Docker services."""
import tempfile,json,os,ast,pathlib,re,sys,time,unittest
P=pathlib.Path
src=P(__file__).resolve().parents[1]/'q1-runner.py'
class Checks(unittest.TestCase):
 def setUp(self):
  self.ctx={'P':P,'json':json,'os':os,'re':re,'time':time}
  for node in ast.parse(src.read_text(encoding='utf-8')).body:
   if isinstance(node,ast.FunctionDef):
    exec(compile(ast.Module(body=[node],type_ignores=[]),'q1-runner.py','exec'),self.ctx)
  self.tmp=tempfile.TemporaryDirectory(dir='.')
  self.cwd=os.getcwd()
  os.chdir(self.tmp.name)
  self.ctx['root']=P.cwd()
 def tearDown(self):
  os.chdir(self.cwd);self.tmp.cleanup()
 def test_board_source_and_fallback(self):
  src=P('gpuinfo')
  calls=[]
  self.ctx['api']=lambda path:calls.append(path) or {'gpuFamily':'Mali-G610'}
  family=self.ctx['board_family']
  for data in (None,b' ',b'\xff',b'Mali'):
   if data is not None:src.write_bytes(data)
   self.assertEqual(family(src),'Mali-G610')
  src.write_text('Mali-G710 4 cores')
  self.assertEqual(family(src),'Mali-G710')
  self.assertEqual(calls,['/host']*4)
  self.ctx['api']=lambda path:{}
  with self.assertRaises(RuntimeError):family(P('missing'))
  match=self.ctx['board_renderer_matches']
  self.assertTrue(match('Mali-G610','ARM Mali-G610 MC4'))
  self.assertFalse(match('Mali-G61','ARM Mali-G610'))
 def test_upload_choice(self):
  fn=self.ctx['qa_share_choice']
  app='test.qphone.qa'
  def node(text):
   return '<node package="com.android.vending" text="'+text+'"/>'
  xml='<hierarchy>'+''.join(map(node,['Google Play Protect','要傳送應用程式進行安全檢查嗎？', app,'Play Protect 無法識別此應用程式。為保障你和其他使用者，請將應用程式傳送給 Google 進行安全檢查。']))
  for label in ('一律傳送不明應用程式','這次傳送','不要傳送'):
   xml+='<node package="com.android.vending" clickable="true" enabled="true" bounds="[4,8][8,12]">'+node(label)+'</node>'
  xml+='</hierarchy>'
  self.assertEqual(fn(xml,app),('6','10'))
  for bad in [xml.replace('不要傳送','仍然安裝'),xml.replace(app,'test.other'),xml.replace('com.android.vending','app.other'),xml[:-4]]:
   self.assertIsNone(fn(bad,app))
 def test_selection_v2(self):
  rows=[dict(id='new',androidVersions=[15],q1Validation=dict(targets=[15,16])),
        dict(id='only16',androidVersions=[16],q1Validation=dict(targets=[16])),
        dict(id='blocked',androidVersions=[15],q1Validation=dict(targets=[15],blocked=['x']))]
  self.ctx.update(mode="six",rep={"warnings":[]})
  batches=self.ctx["select"](rows)
  self.assertEqual(len(batches),3)
  self.assertEqual([b[0]['model'] for b in batches],['new']*3)
  self.assertTrue(all(b[1]['model']!='blocked' for b in batches))
  self.ctx.update(mode="newest")
  self.assertEqual(len(self.ctx["select"](rows)),1)
 def test_gpu_compare_selects_new_valid_profiles_per_version(self):
  import importlib.util
  if importlib.util.find_spec('PIL') is None:self.skipTest('Pillow required by external samples')
  sys.path.insert(0,str(src.parent))
  try:import gpu_compare
  finally:sys.path.pop(0)
  self.ctx.update(mode='full',compare_gpu=True,gpu_compare=gpu_compare,folder=P.cwd(),rep={'warnings':[]})
  rows=[dict(id='ref',androidVersions=[15,16],q1GpuModes=['default','board'])]
  for version in (15,16):
   for index in (0,1,2,3):
    model='future-%d-%d'%(version,index)
    path=P(model+'.json')
    path.write_text('{}')
    os.utime(path,(100+index,100+index))
    rows.append(dict(id=model,local=True,androidVersions=[version],q1Validation=dict(targets=[version],blocked=index==3),q1GpuModes=['default','board']))
  rows.append(dict(id='board-only',androidVersions=[15,16],q1GpuModes=['board']))
  batches=self.ctx['select'](rows)
  self.assertEqual(self.ctx['rep']['gpuSkipped'][0]['model'],'board-only')
  for i,v in enumerate((15,16)):
   self.assertEqual([b[i]['model'] for b in batches],['ref','future-%d-2'%v,'future-%d-1'%v])
  with self.assertRaises(RuntimeError):self.ctx['select'](rows[:2])
  # A single group must never acquire the full six-phone verdict.
  pair=dict(rows=[dict(os=v,model='ref') for v in (15,16)])
  with self.assertRaisesRegex(RuntimeError,'机型不完整'):gpu_compare.verify(pair,P.cwd())
  pair['gpuRetryGroup']=1
  with self.assertRaisesRegex(RuntimeError,'模式回归不完整'):gpu_compare.verify(pair,P.cwd())
  self.assertNotIn('gpuComparisonVerified',pair)
  self.assertNotIn('gpuRetryVerified',pair)
 def test_scope(self):
  self.assertEqual([v for v in range(12,19) for g in (True,False) if self.ctx['targets'](dict(androidVersion=v,gapps=g))],[15,16])
 def test_incomplete(self):
  r={'checks':[],'warnings':[],'errors':[]}
  self.ctx['health']({},r,'')
  self.assertIn('设备自检',r['errors'])
  self.assertIn('联网',r['errors'])
 def test_epoch(self):
  r={'checks':[],'warnings':[],'errors':[]}
  p={'net':dict(ok=True,validated=True,https=True,boot='A'),'gmsInit':dict(state='complete',boot='B')}
  self.ctx['health'](p,r,'')
  self.assertIn('联网',r['errors'])
 def test_interrupted(self):
  j={'name':'R6QA-112233aabbcc-16-1','model':'demo','os':16,'id':'987654324321'}
  self.ctx['write']('latest.json',{'state':'running','id':'112233aabbcc'})
  self.ctx['write']('owned.json',[j])
  seen=[]
  self.ctx['phones']=lambda:[dict(name='different',androidVersion=16,gapps=True,id=j['id'],modelId='demo')]
  self.ctx['api']=lambda *a,**k:seen.append(a)
  self.ctx['recovery']()
  res=self.ctx['read']('latest.json')
  self.assertEqual(res['state'],'interrupted')
  self.assertFalse(res['clean'])
  self.assertFalse(seen)
  self.assertEqual(self.ctx['read']('owned.json'),[j])
 def test_trash_belongs_to_run(self):
  removed=[]
  prefix='123456789123'
  old=prefix+'-20261218-120000'
  new=prefix+'-20261220-120000'
  items=[dict(phoneId=prefix,kind='delete',name=k) for k in [old,new,prefix+'-restore-20261219-130000']]
  self.ctx['api']=lambda path,**k: items if path=='/trash' else removed.append(path)
  self.ctx['trash'](dict(id=prefix))
  self.assertEqual(removed,[])
  self.ctx['trash'](dict(id=prefix,priorTrash=[old]))
  self.assertEqual(removed,['/trash/'+new])
 def test_intent_without_response(self):
  self.ctx['write']('latest.json',{'state':'running','id':'112233aabbcc'})
  self.ctx['phones']=lambda:[]
  self.ctx['api']=lambda path:[] if path=='/trash' else self.fail(path)
  self.ctx['reserve']([],dict(name='R6QA-112233aabbcc-16-1',os=16,model='demo'))
  self.ctx['recovery']()
  self.assertFalse(self.ctx['read']('latest.json')['clean'])
  self.assertEqual(len(self.ctx['read']('owned.json')),1)
 def test_trash_must_be_gone(self):
  for v in (15,16):
   j=dict(name='R6QA-112233aabbcc-%d-1'%v,model='demo',os=v,id='123456789123')
   self.ctx['write']('latest.json',dict(state='running',id='112233aabbcc'))
   self.ctx['phones']=lambda:[]
   items=[dict(phoneId=j['id'],kind='delete',name=j['id']+'-20261220-121212')]
   calls=[]
   self.ctx['api']=lambda path,**kw:items if path=='/trash' else calls.append(path)
   self.assertFalse(self.ctx['clear']([j]))
   self.assertEqual(calls,[])
   j['priorTrash']=[]
   self.assertFalse(self.ctx['clear']([j]))
   self.assertEqual(self.ctx['read']('owned.json'),[j])
   items.clear()
   self.assertTrue(self.ctx['clear']([j]))
 def test_cleanup(self):
  j={'name':'R6QA-112233aabbcc-15-1','model':'demo','os':15,'id':'123456789123'}
  self.ctx['write']('owned.json',[j])
  self.ctx['write']('latest.json',{'state':'running','id':'112233aabbcc'})
  active=[dict(name=j['name'],androidVersion=15,status='running',gapps=True,id=j['id'],modelId='demo')]
  self.ctx['phones']=lambda:active
  seen=[]
  def api(path,*a,**k):
   seen.append(path)
   if path.endswith('/stop'):active[0]['status']='stopped'
   if path.endswith(j['id']):active.clear()
   if path=='/trash':return [{'phoneId':'000000000000','name':'keep'}]
  self.ctx['api']=api
  self.ctx['recovery']()
  self.assertEqual(seen,['/phones/'+j['id']+'/stop','/phones/'+j['id'],'/trash'])
  self.assertEqual(self.ctx['read']('owned.json'),[])
  self.assertTrue(self.ctx['read']('latest.json')['clean'])
if __name__=='__main__':unittest.main()
