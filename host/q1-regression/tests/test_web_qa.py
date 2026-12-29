import sys
import unittest
from pathlib import Path

sys.path.insert(0,str(Path(__file__).resolve().parents[1]))
import web_qa as qa
import site_qa


class BrowserQA(unittest.TestCase):
    def test_only_retry_intro_with_same_process(self):
        r=dict(mainPid='42',newEvents=[],notificationIntro='seen')
        self.assertTrue(qa.retry_local_page(r,'页面未就绪','42'))
        for v in [dict(newEvents=['am_crash']),dict(notificationIntro=''),dict(navigationRetry='done')]:
            self.assertFalse(qa.retry_local_page(dict(r,**v),'页面未就绪','42'))
        self.assertFalse(qa.retry_local_page(r,'页面未就绪','43'))
        self.assertFalse(qa.retry_local_page(r,'权限或对话框遮挡','42'))

    def test_chrome_late(self):
        t = [0]
        def execute(*args):
            if t[0] < 52:
                return ''
            return 'package:/chrome' if args[0]=='pm' else qa.CHROME+'/.Main'
        def advance(n):
            t[0] += n
        self.assertEqual(qa.wait_chrome(execute,80,lambda:t[0],advance),54)
        with self.assertRaises(RuntimeError):
            qa.wait_chrome(lambda *a:'',8,lambda:t[0],advance)

    def test_popup_or_exit(self):
        page=[dict(package=qa.CHROME,text='Q1-WEB-ABC')]
        focus=qa.CHROME+'/ChromeTabbedActivity'
        self.assertEqual(qa.page_state(focus,page,'ABC','7','7'),'通过')
        self.assertNotEqual(qa.page_state(focus,page,'XYZ','7','7'),'通过')
        self.assertIn('进程',qa.page_state(focus,page,'ABC','7','8'))
        for dialog in [dict(package='com.google.android.permissioncontroller'),
                       dict(package=qa.CHROME,text='允許'),dict(resId='permission_allow_button')]:
            self.assertIn('遮挡',qa.page_state(focus,page+[dialog],'ABC','7','7'))
        self.assertFalse(qa.valid_png(b'\x89PNG\r\n\x1a\n'))

    def test_external(self):
        nodes=site_qa.site_nodes('<hierarchy><node package="com.android.chrome" text="Country: Singapore" class="android.webkit.WebView"/><node package="com.android.chrome" resource-id="com.android.chrome:id/url_bar" text="example.test"/></hierarchy>')
        self.assertEqual(site_qa.observed_region(nodes),'SG')
        self.assertEqual(site_qa.observed_region([dict(package=qa.CHROME,text="Singapore")]),'')
        self.assertEqual(site_qa.site_state(qa.CHROME+'/ChromeTabbedActivity',nodes,'https://example.test/','5','5'),'通过')
        self.assertNotEqual(site_qa.site_state(qa.CHROME+'/ChromeTabbedActivity',nodes,'https://elsewhere.test/','5','5'),'通过')
        nodes[0].update(resId='compositor_view_holder',**{'class':'android.view.View'})
        self.assertIn('正文待核对',site_qa.site_state(qa.CHROME+'/ChromeTabbedActivity',nodes,'https://example.test/','5','5'))
        intro = [dict(package=qa.CHROME,resId='notification_permission_rationale_title')]
        self.assertTrue(qa.chrome_intro(qa.CHROME+'/ChromeTabbedActivity',intro))
        self.assertFalse(qa.chrome_intro(qa.CHROME+'/ChromeTabbedActivity',intro+[dict(package='android')]))

    def test_local_http_accessibility_warning(self):
        nodes=[dict(package=qa.CHROME,resId='url_bar',text='127.0.0.1:1234/key. Connection is not secure'),
               {'package':qa.CHROME,'resId':'view','class':'android.webkit.WebView','text':'WebGL'}]
        def state(target):
            return site_qa.site_state(qa.CHROME+'/ChromeTabbedActivity',nodes,target,'12','12')
        self.assertEqual(state('http://127.0.0.1:1234/key'),'通过')
        for url in ['https://127.0.0.1:1234/key','http://127.0.0.1:1234/other','http://127.0.0.1:4321/key']:
            self.assertEqual(state(url),'目标站点未确认')
        nodes[1].update(resId='compositor_view_holder',**{'class':'android.view.View'})
        self.assertEqual(state('http://127.0.0.1:1234/key'),'仅截图，正文待核对')

    def test_region_sources(self):
        node={'country':'HK','timezone':'Asia/Hong_Kong'}
        self.assertEqual(qa.check_region(node,node['timezone'])['state'],'partial')
        self.assertEqual(qa.check_region(node,node['timezone'],'SG')['state'],'review')
        self.assertEqual(qa.check_region(node,node['timezone'],'HK')['state'],'verified')
        self.assertEqual(qa.check_region(node,'Asia/Singapore','HK')['state'],'review')
        self.assertEqual(qa.check_region(node,node['timezone'],'SG','HK')['state'],'review')

    def test_fresh_focus(self):
        from unittest.mock import patch
        f=qa.CHROME+'/ChromeTabbedActivity'
        samples=iter(['mCurrentFocus=null',f,f,f])
        trees=iter([['stale'],['fresh']])
        with patch.object(qa.time,'sleep'):
            self.assertEqual(qa.stable_ui(lambda:next(samples),lambda:next(trees)),(f,['fresh']))
            self.assertEqual(qa.stable_ui(lambda:'mCurrentFocus=null',lambda:['old']),('',[]))

    def test_navigation(self):
        def check(address='example.test/article?q=new',text='Allow',extra=None):
            nodes=[dict(package=qa.CHROME,resId='url_bar',text=address),
                   {'package':qa.CHROME,'resId':'view','class':'android.webkit.WebView','text':text}]
            return site_qa.site_state(qa.CHROME+'/ChromeTabbedActivity',nodes+(extra or []),
                                      'https://example.test/article?q=new','12','12')
        self.assertEqual(check(),'通过')
        for url in ['example.test/','example.test/article?q=old','example.test:8080/article?q=new']:
            self.assertNotEqual(check(url),'通过')
        self.assertNotEqual(check(text=''),'通过')
        self.assertIn('遮挡',check(extra=[dict(package='com.android.systemui',resId='alertTitle')]))

    def test_solid_screen(self):
        import struct,zlib
        def chunk(t,b):
            return struct.pack('>I',len(b))+t+b+struct.pack('>I',zlib.crc32(t+b))
        def png(raw):
            return (b'\x89PNG\r\n\x1a\n'+chunk(b'IHDR',struct.pack('>IIBBBBB',2,2,8,2,0,0,0))
                    +chunk(b'IDAT',zlib.compress(raw))+chunk(b'IEND',b''))
        self.assertFalse(qa.valid_png(png(bytes(14))))
        self.assertFalse(qa.valid_png(png(b'\1abc'+bytes(3)+b'\2'+bytes(6))))
        self.assertTrue(qa.valid_png(png(bytes(13)+b'\1')))

    def test_region_required(self):
        from unittest.mock import patch
        from tempfile import TemporaryDirectory
        from types import SimpleNamespace
        def shell(device,*args):
            if 'Q1_SCAN_OK' in args[-1]:return '1 356 1234\nQ1_SCAN_OK'
            if args[0]=='pidof':return '17'
            if args[0]=='getprop':return 'Asia/Hong_Kong'
            if 'dumpsys' in args[-1]:return qa.CHROME+'/ChromeTabbedActivity'
            if args[0]=='sh':
                return ('<hierarchy><node package="com.android.chrome" text="Country: Singapore" class="android.webkit.WebView"/>'
                        '<node package="com.android.chrome" resource-id="com.android.chrome:id/url_bar" text="example.test"/></hierarchy>')
            return ''
        with TemporaryDirectory(dir='.') as folder, patch.object(site_qa,'wait_chrome',return_value=0), \
             patch.object(site_qa.time,'sleep'), patch.object(site_qa,'valid_png',return_value=True), \
             patch.object(site_qa.subprocess,'run',return_value=SimpleNamespace(returncode=0,stdout=b'test')):
            for expected in ('HK',''):
                report=site_qa.checked_site('test','https://example.test',shell,'ui',Path(folder)/(expected+'-shot.png'),
                                            dict(country='HK',timezone='Asia/Hong_Kong'),expected)
                self.assertEqual(report['region']['state'],'review')
                self.assertEqual(report['err'],bool(expected))

    def test_recovered_crashes_fail_current_sample_only(self):
        from unittest.mock import Mock
        old=' 1797671309.700 354 3047 I am_anr : [0,2799,com.android.chrome,123,reason]\n'
        def log(rows):
            return '1 356 18217\n'+rows+'Q1_SCAN_OK'
        other=old.replace('chrome,','chrome:renderer,')
        report={}
        with qa.watch_chrome(Mock(side_effect=[log(old),log(old+other)]),report):
            pass
        self.assertEqual(report['newEvents'],[])
        for tag in ('am_anr','am_crash','am_proc_died'):
            latest=old.replace('am_anr',tag).replace('.700','.900')
            with self.assertRaisesRegex(RuntimeError,'Chrome 新增'):
                with qa.watch_chrome(Mock(side_effect=[log(old),log(latest)]),report):
                    pass
            self.assertEqual(report['newEvents'],[tag])

    def test_bad_baseline_never_passes(self):
        from unittest.mock import Mock
        initial='1 356 18217\nQ1_SCAN_OK'
        for value in ('', '1 356 18217',initial.replace('18217','22222'),initial.replace('356','811')):
            with self.assertRaisesRegex(RuntimeError,'无法核对|重启'):
                with qa.watch_chrome(Mock(side_effect=[initial,value]),{}):
                    pass
        with self.assertRaisesRegex(RuntimeError,'系统无响应窗口'):
            qa.stable_ui(lambda:'Application Not Responding: com.android.chrome',
                         lambda:self.fail('should not dump the UI'))

    def test_fault_rejects_site_screenshot(self):
        from unittest.mock import patch, Mock
        from tempfile import TemporaryDirectory
        ok='1 356 18217\nQ1_SCAN_OK'
        bad=ok.replace('Q1_SCAN','1797671309.700 354 3047 I am_anr : [0,2799,com.android.chrome,0,reason]\nQ1_SCAN')
        with TemporaryDirectory(dir='.') as folder, patch.object(site_qa,'wait_chrome',return_value=0), \
             patch.object(site_qa,'_visit',return_value=dict(_image=b'image',state='通过',err=False)):
            path=Path(folder)/'shot.png'
            report=site_qa.checked_site('phone','https://example.test',Mock(side_effect=[ok,bad]),'ui',path)
            self.assertTrue(report['err'])
            self.assertIn('无响应',report['state'])
            self.assertFalse(path.exists())
            self.assertNotIn('_image',report)

    def test_draw_gate(self):
        from unittest.mock import patch, Mock
        proc=Mock()
        proc.poll.return_value=None
        for available,expected in (([], 'timeout'),([proc.stdout], 'callback')):
            report={}
            with patch.object(qa.io_select,'select',return_value=(available,[],[])) as select:
                qa.await_draw(proc,report,qa.time.monotonic())
            self.assertEqual(report['firstReadTrigger'],expected)
            self.assertEqual('callbackSeconds' in report, bool(available))
            select.assert_called_once_with([proc.stdout],[],[],12)
            proc.stdout.readline.assert_not_called()

    def test_batch_limits_and_releases_on_error(self):
        from concurrent.futures import ThreadPoolExecutor
        from threading import Event, Lock
        from unittest.mock import patch
        active=peak=0
        full=Event()
        lock=Lock()
        def task(m,report):
            nonlocal active,peak
            with lock:
                active+=1
                peak=max(peak,active)
                if active==2:full.set()
            try:
                self.assertTrue(full.wait(3))
                if m['index']==0:raise RuntimeError('failure')
            finally:
                with lock:active-=1
        from contextlib import nullcontext
        def verify(ok, reason):
            if not ok:raise RuntimeError(reason)
        with patch.dict(vars(qa),dict(_web_qa=task,err=str,owned=lambda m:None,clean={},require=verify,
                        stream=lambda *a:nullcontext(),checkpoint=lambda *a:None,healthy=lambda *a:True,
                        matrix_ok=lambda frame:True)),ThreadPoolExecutor(6) as pool:
            jobs=[pool.submit(qa.web_qa,dict(index=i,id=str(i),result={})) for i in range(6)]
            with self.assertRaisesRegex(RuntimeError,'failure'):jobs[0].result(timeout=5)
            for job in jobs[1:]:job.result(timeout=5)
        self.assertEqual(peak,2)
        with qa.browser_slot({}),qa.browser_slot({}),qa.browser_slot(r:={},stress=True):
            self.assertEqual(r['scheduling'],'stress')

    def test_profile_without_apk(self):
        frame=dict(readback=dict(pixels=16384,changed=0,errors=0,different=0,control=1,maxTexture=8192),
                   png=dict(frames=8,mismatches=0),pageGrid=dict(detected=256,unexpected=0,repeat=0,residual=0))
        for limit,count in [(16384,2),(8192,0),(None,0)]:
            result={'warnings':[]}
            profile={'gpu':{'glParams':{'MAX_TEXTURE_SIZE':limit}}}
            report={}
            observed=dict(frame,context=dict(renderer=9,version='WebGL  1',details='a'*201,other='discard'))
            qa.check_web_graphics(dict(webgl=observed,webgl2=frame),report,result,profile)
            self.assertEqual(report['contexts']['webgl']['context'],dict(version='WebGL 1',details='a'*200))
            self.assertEqual(report['contexts']['webgl2']['context'],{})
            self.assertEqual(len(result['warnings']),count)

    def test_independent_graphics_verdicts(self):
        for bad in ('none','missing','boolean','repeat','png','control','decode','grid','residual','gridMissing'):
            entry=lambda:dict(readback=dict(pixels=16384,changed=0,errors=0,different=1,control=1,maxTexture=8192),
                              png=dict(frames=8,mismatches=0),pageGrid=dict(detected=256,unexpected=0,repeat=0,residual=0))
            payload={'webgl':entry(),'webgl2':entry()}
            result={'nativeGraphics':{'declaredMaxTexture':16384},'warnings':[]}
            out={}
            if bad=='missing':del payload['webgl2']
            if bad=='boolean':payload['webgl2']['readback']['errors']=False
            if bad=='repeat':payload['webgl2']['readback']['changed']=1
            if bad=='control':payload['webgl2']['readback']['control']=0
            if bad=='grid':payload['webgl2']['pageGrid']['repeat']=False
            if bad=='residual':payload['webgl2']['pageGrid']['residual']=1
            if bad=='gridMissing':del payload['webgl2']['pageGrid']
            if bad=='png':payload['webgl2']['png']['mismatches']=1
            if bad=='decode':payload['webgl2']['png']['error']='decode'
            if bad=='none':
                qa.check_web_graphics(payload,out,result)
                self.assertTrue(any('纹理上限' in x for x in result['warnings']))
            else:
                with self.assertRaisesRegex(RuntimeError,'WebGL 2'):
                    qa.check_web_graphics(payload,out,result)
            self.assertEqual(out['contexts']['webgl']['readState'],'passed')
            self.assertEqual(out['contexts']['webgl2']['readState']=='passed',bad in ('none','png','decode','grid','residual','gridMissing'))
            self.assertEqual(out['contexts']['webgl2']['pngState']=='passed',bad not in ('missing','png','decode'))
