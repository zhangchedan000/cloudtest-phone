"""Offline checks for the actual embedded runner. No Android or Docker calls."""
import ast
import concurrent.futures
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time
import unittest
from types import SimpleNamespace

RUNNER = Path(__file__).resolve().parents[1] / 'q1-runner.py'
PKG = 'test.qphone.qa'
APK = 'a' * 64
SESSION = 'Active install sessions:\n{}\nHistorical install sessions:\nSession 17:\n'
BASE = 'package:/system/vending.apk=com.android.vending versionCode:42\n'
INSTALLED = BASE + 'package:/data/app/test/base.apk=test.qphone.qa versionCode:1\n'


class InstallTests(unittest.TestCase):
 def setUp(self):
  self.tmp = tempfile.TemporaryDirectory(dir='.')
  self.addCleanup(self.tmp.cleanup)
  self.folder = Path(self.tmp.name)
  self.actions = []
  self.commits = ['timeout']
  self.packages = [BASE]
  self.session = SESSION.format('')
  self.focus = 'mCurrentFocus=Window{1 u0 com.android.launcher/.Main}'
  self.events = ''
  self.digest = APK
  self.elapsed = 0
  self.ctx = dict(P=Path, root=self.folder, out=self.folder, time=SimpleNamespace(
   monotonic=lambda: self.elapsed, sleep=self.wait, strftime=time.strftime),
   subprocess=SimpleNamespace(run=self.fake, TimeoutExpired=subprocess.TimeoutExpired),
   clean={}, pkg=PKG, rep={'apk': APK}, sha=lambda _: APK, owned=lambda _: True,
   re=re, concurrent=concurrent, json=json, os=os, err=lambda e: str(e))
  for node in ast.parse(RUNNER.read_text(encoding='utf-8')).body:
   if isinstance(node,(ast.FunctionDef,ast.ClassDef)) and node.name in ('QAInstall','write','now','require','install'):
    exec(compile(ast.Module(body=[node],type_ignores=[]),str(RUNNER),'exec'),self.ctx)

 def wait(self,seconds):
  self.elapsed += seconds

 def fake(self,args,**kwargs):
  def done(raw='',code=0):return subprocess.CompletedProcess(args,code,raw,'')
  if 'install-create' in args:
   self.actions.append('create')
   return done('Success: created install session [17]\n')
  if 'install-write' in args:return done('Success: streamed 33103 bytes\n')
  if 'install-commit' in args:
   self.actions.append('commit')
   result=self.commits.pop(0)
   if result=='timeout':
    self.wait(kwargs['timeout'])
    raise subprocess.TimeoutExpired(args,kwargs['timeout'])
   if result=='success':return done('Success\n')
   return done('Failure ['+result+': token=private]',1)
  if '--show-versioncode' in args:
   self.actions.append('list')
   return done(self.packages.pop(0) if len(self.packages)>1 else self.packages[0])
  if 'sha256sum' in args:return done(self.digest+'  /data/app/test/base.apk')
  if 'Active install' in args[-1]:return done(self.session)
  if 'window displays' in args[-1]:return done(self.focus)
  if 'logcat' in args[-1]:return done(self.events)
  if 'cp' in args or 'chmod' in args:return done()
  raise AssertionError(args)

 def exercise(self,version=16,fail=False):
  m=dict(name='qa',id='123456789abc',os=version,model='future-model-'+str(version),
         board=SimpleNamespace(rows=[]),result={'warnings':[]})
  if fail:
   with self.assertRaises(RuntimeError):self.ctx['install'](m)
  else:self.ctx['install'](m)
  d=m['result']['installation']
  self.assertEqual(d['state'],'failed' if fail else 'verified')
  self.assertEqual(d,json.loads((self.folder/d['file']).read_text(encoding='utf-8')))
  self.assertNotIn('private',json.dumps(d))
  self.assertLessEqual(d['seconds'],330)
  return d

 def test_timeout_already_installed(self):
  self.packages=[INSTALLED]
  d=self.exercise()
  self.assertEqual(self.actions,['create','commit','list'])
  self.assertEqual(d['attempts'][0]['outcome'],'timeout')
  self.assertEqual(d['installedSHA256'],APK)

 def test_delayed_verification_observes_one_session(self):
  m=dict(name='qa',id='123456789abc',result={'warnings':[]})
  ins=self.ctx['QAInstall'](m)
  flags=iter([[],['requested'],['confirmation'],['confirmation']])
  ins.snapshot=lambda attempt,reason:dict(verification=next(flags))
  seen=[]
  def result(timeout=None):
   if len(seen)==4:return 'Success'
   seen.append(timeout)
   raise concurrent.futures.TimeoutError()
  calls=[]
  def decline(pending):
   calls.append(True)
   ins.report['sampleUpload']='decline-requested'
  ins.decline_sample_upload=decline
  pending=SimpleNamespace(done=lambda:False,result=result)
  self.assertEqual(ins.observe_commit(pending,{}),'Success')
  self.assertEqual(seen,[20,10,10,10])
  self.assertEqual(calls,[True])

 def test_active_finishes_without_duplicate(self):
  self.session=SESSION.format(' Session 17:\n   appPackageName=test.qphone.qa')
  self.packages=[BASE,INSTALLED]
  d=self.exercise(15)
  self.assertEqual(len(d['attempts']),1)
  self.assertEqual(d['snapshots'][0]['session'],'active')

 def test_active_does_not_finish(self):
  self.session=SESSION.format(' Session 17:')
  self.exercise(fail=True)
  self.assertEqual(self.actions.count('commit'),1)

 def test_timeout_then_idle_retries_once(self):
  self.packages=[BASE,BASE,BASE,INSTALLED]
  self.commits=['timeout','success']
  d=self.exercise(15)
  self.assertEqual([a['outcome'] for a in d['attempts']],['timeout','success'])
  self.assertEqual(self.actions.count('commit'),2)

 def test_permanent_failure_and_denial(self):
  for reason in ['INSTALL_FAILED_VERIFICATION_FAILURE','INSTALL_FAILED_UPDATE_INCOMPATIBLE','INSTALL_FAILED_ABORTED','unknown']:
   self.commits=[reason]
   self.actions=[]
   self.exercise(fail=True)
   self.assertEqual(self.actions.count('commit'),1)

 def test_waiting_for_confirmation(self):
  self.focus='mCurrentFocus=Window{1 u0 com.android.vending/.PlayProtectDialogsActivity}'
  d=self.exercise(fail=True)
  self.assertIn('confirmation',d['snapshots'][0]['verification'])
  self.assertEqual(self.actions.count('commit'),1)

 def test_event_denial(self):
  self.events='test.qphone.qa INSTALL_FAILED_USER_RESTRICTED token=private'
  self.exercise(fail=True)
  self.assertEqual(self.actions.count('commit'),1)

 def test_unknown_cannot_retry(self):
  for listing,sess in [('',SESSION.format('')),(BASE,'truncated'),(BASE,SESSION.format(' Session unknown:'))]:
   self.commits=['timeout']
   self.actions=[]
   self.packages=[listing]
   self.session=sess
   self.exercise(fail=True)
   self.assertEqual(self.actions.count('create'),1)

 def test_device_session_headers(self):
  parse=self.ctx['QAInstall'].session
  text='Active install sessions:\n  Active Session 89:\n    appPackageName=other\n  Active Session 17:\nFinalized install sessions:\n  Finalized Session 24:\nHistorical install sessions:'
  self.assertEqual(parse(text,'17'),'active')
  self.assertEqual(parse(text,'24'),'idle')
  self.assertEqual(parse(text.split('Finalized')[0],'24'),'unknown')
  empty='Active install sessions:\n  \nFinalized install sessions:\n  \nHistorical install sessions:'
  self.assertEqual(parse(empty,'17'),'idle')
  self.assertEqual(parse(SESSION.format(' Session 222:\n   appPackageName=test.qphone.qa'),'17'),'active')

 def test_wrong_apk(self):
  self.packages=[INSTALLED]
  self.digest='b'*64
  self.commits=['success']
  self.exercise(fail=True)
  self.assertEqual(self.actions.count('commit'),1)

 def test_second_timeout_is_bounded(self):
  self.commits=['timeout','timeout']
  self.exercise(fail=True)
  self.assertEqual(self.actions.count('commit'),2)

 def test_new_models_normal(self):
  for v in [15,16]:
   self.packages=[INSTALLED]
   self.commits=['success']
   d=self.exercise(v)
   self.assertEqual(d['versionCode'],1)
   self.assertEqual(len(d['attempts']),1)

if __name__=='__main__':unittest.main()
