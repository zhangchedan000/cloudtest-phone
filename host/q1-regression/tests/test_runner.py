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
