from pathlib import Path
import sys
import unittest

sys.path.insert(0,str(Path(__file__).resolve().parents[1]))
import gpu_watch as gpu


class GpuWatchTests(unittest.TestCase):
    def test_embedded_runner(self):
        root=Path(__file__).resolve().parents[1]
        read=lambda name:(root/name).read_text(encoding='utf8')
        web=read('web_qa.py').replace('/*Q1_PRESENTATION*/',read('presentation.js'),1)
        code='\n'.join([read('gpu_watch.py'),web,read('q1-runner.py')])
        compile(code,'embedded','exec')
        self.assertLess(len(code.encode()),131072)
        ns={}
        exec(read('gpu_watch.py')+'\n'+web,ns)
        self.assertEqual(ns['WEB_PAGE'].count('async function presentationChecks('),1)
        self.assertNotIn('/*Q1_PRESENTATION*/',ns['WEB_PAGE'])
        self.assertTrue(callable(ns['stream']))

    def setUp(self):
        self.monitor=gpu.Stream(lambda *a:self.monitor.consume(['Q1Probe: '+a[-1]]))
        self.log='100.010 chromium: GPU process exited unexpectedly: exit_code=9\n101.500 Q1Probe: '+self.monitor.marker
        self.pid=43
        self.frame={}

    def command(self,*args,**kw):
        if args[0]=='dumpsys':
            return 'ApplicationExitInfo #0 process=com.android.chrome:privileged_process0 pid=43 reason=5 status=2'
        return '  %d com.android.chrome:privileged_process0\nQ1_END'%self.pid

    def collect(self):
        self.monitor.consume(self.log.splitlines())
        for k in ['local','webgl','webgl2','canvas']:
            gpu.checkpoint(self.frame,k,self.command,self.monitor)

    def test_old_exit_not_counted(self):
        self.collect()
        self.assertTrue(gpu.healthy(self.frame))

    def test_missing_marker_fails(self):
        self.monitor.barrier=lambda phase:False
        self.collect()
        self.assertFalse(gpu.healthy(self.frame))

    def test_context_failure_and_exit_zero_counted_once(self):
        self.log+='\n101.750 43 44 E chromium: GPU state invalid after WaitForGetOffsetInRange.'
        self.log+='\n101.800 43 44 E chromium: GPU process exited unexpectedly: exit_code=0'
        self.log+='\n102.200 43 44 E chromium: Reinitialized the GPU process after a crash.'
        self.collect()
        w=self.frame['gpuWatch']
        self.assertFalse(gpu.healthy(self.frame))
        self.assertEqual([x['kind'] for x in w['events']],['invalid','exit','reinit'])
        self.assertEqual(w['events'][1]['code'],0)
        self.assertEqual(w['exitReasons'][0]['reason'],'5')

    def test_device_warning_is_not_chrome_exit(self):
        self.log+='\n101.750 777 789 E OtherApp: VK_ERROR_DEVICE_LOST'
        self.log+='\n101.800 chromium: GPU process exited unexpectedly: exit_code=9'
        self.collect()
        self.assertTrue(gpu.healthy(self.frame))
        self.assertEqual([e['pid'] for e in self.frame['gpuWatch']['unattributed']],['777',None])

    def test_mentions_are_not_process_identity(self):
        self.log+='\n101.750 900 901 E OtherApp: VK_ERROR_DEVICE_LOST while sharing with com.android.chrome'
        self.log+='\n101.800 123 456 I am_crash: [0,41,other.app,0,com.android.chrome:privileged_process0]'
        self.log+='\n101.900 900 901 I OtherApp: am_proc_died: [0,41,com.android.chrome:privileged_process0,0,0]'
        self.collect()
        self.assertTrue(gpu.healthy(self.frame))
        self.assertEqual([e['pid'] for e in self.frame['gpuWatch']['unattributed']],['900'])

    def test_chrome_exit_before_first_sample(self):
        self.log+='\n101.750 123 456 I am_proc_died: [0,41,com.android.chrome:privileged_process0,0,0]'
        self.collect()
        self.assertFalse(gpu.healthy(self.frame))

    def test_pid_change_and_missing_sample(self):
        self.collect()
        self.frame['gpuWatch']['samples'][2]['privileged']=['72']
        self.assertFalse(gpu.healthy(self.frame))
        self.frame['gpuWatch']['samples'].pop(2)
        self.assertFalse(gpu.healthy(self.frame))

    def test_matrix_requires_distinct_draws(self):
        rows=[dict(kind=k,width=w,aa=a,keep=b,ok=True)
              for k in ('webgl','webgl2') for w in (128,640)
              for a in (False,True) for b in (False,True)]
        frame=dict(browser=dict(presentation=rows))
        self.assertTrue(gpu.matrix_ok(frame))
        rows[-1]['ok']=False
        self.assertFalse(gpu.matrix_ok(frame))
        rows[-1]=rows[0]
        self.assertFalse(gpu.matrix_ok(frame))
