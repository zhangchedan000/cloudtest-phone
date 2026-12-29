import runpy
import unittest
from pathlib import Path
from types import SimpleNamespace

imp = runpy.run_path(str(Path(__file__).with_name('import-model.py')))


class StoreTargets(unittest.TestCase):
    def test_unknown_versions(self):
        for p in ({}, {"androidVersions": None}, {"androidVersions": []}):
            imp["reconcile_hardware"](p, {})
            self.assertEqual(p["androidVersions"], [])
            self.assertEqual(imp["store_targets"](p), [15, 16])

    def test_cross_version(self):
        for version, targets in [(14,[15,16]),(15,[15,16]),(16,[16]),(17,[])]:
            p = dict(id='sample', androidVersions=[version], values={'resolution':dict(w=0,h=2000)})
            imp['gms_power'](SimpleNamespace(files={'charge_full_design':b'4600000'}),p)
            r = imp['q1_preflight'](p)
            if targets:
                self.assertEqual(p['gmsPower']['designCapacityMah'],4600)
                self.assertTrue(r['blocked'])
                self.assertEqual(r['targets'], targets)
            else:
                self.assertIsNone(r)
            self.assertEqual(p['androidVersions'],[version])

    def test_conflict(self):
        with self.assertRaises(ValueError):
            imp['gms_power'](SimpleNamespace(files={'charge_full_design':b'4800000'}),
                             dict(androidVersions=[14],batteryDesignMah=4400))

    def test_graphics_auto_validation(self):
        import copy
        for version in (15,16):
            p=dict(id='new', androidVersions=[version], gpuFamily='Other GPU', gpu=dict(glParams={}))
            for n in [None,True,-1,0,1.5,2**31,'1024',16384]:
                p['gpu']['glParams']['MAX_TEXTURE_SIZE']=n
                original=copy.deepcopy(p)
                r=imp['q1_preflight'](p,'Mali-G610')
                self.assertEqual(p,original)
                self.assertEqual(bool(r['blocked']),n!=16384)
                self.assertIn('档案 GPU 与主机配置不同，需核对实际图形能力',r['warnings'])
                if n==16384:self.assertTrue(any('板型参考值' in w for w in r['warnings']))
            p.pop('gpu')
            r=imp['q1_preflight'](p)
            self.assertFalse(r['blocked'])
            self.assertTrue(any('缺纹理上限' in w for w in r['warnings']))
            p['gpu']={'glParams':[]}
            self.assertTrue(imp['q1_preflight'](p)['blocked'])
