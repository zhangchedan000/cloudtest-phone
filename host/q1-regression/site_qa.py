"""Readiness and evidence checks for the board's standalone browser smoke tests."""
import re
import time
import subprocess
import xml.etree.ElementTree as ET
from pathlib import Path
from urllib.parse import urlsplit

from web_qa import check_window, browser_slot, watch_chrome, check_region, CHROME, chrome_intro, page_state, valid_png, wait_chrome, stable_ui


def site_nodes(xml):
    start=xml.find('<hierarchy')
    end=xml.rfind('</hierarchy>')
    if start<0 or end<0:
        return []
    try:
        root=ET.fromstring(xml[start:end+12])
    except ET.ParseError:
        return []
    document={child for view in root.iter('node') if 'WebView' in view.get('class','')
              for child in view.iter('node')}
    return [dict(n.attrib,resId=n.get('resource-id','').split('/')[-1],inDocument=n in document)
            for n in root.iter('node')]


def site_state(focus,nodes,url,pid,current):
    # The top bar alone is insufficient. Require visible document content too.
    host=(urlsplit(url).hostname or '').lower()
    state=page_state(focus,nodes,host,pid,current)
    if state in ('权限或对话框遮挡','进程退出或变化','浏览器不在前台'):
        return state
    pages=[n for n in nodes if n.get('package')==CHROME]
    address=next((n.get('text','') for n in pages if n['resId']=='url_bar'),'')
    target=urlsplit(url)
    # Chrome accessibility may append a spoken HTTP warning to the URL.
    # Only normalize our local HTTP test origin. Keep exact path/port checks.
    if target.scheme=='http' and host=='127.0.0.1':
        address=address.removesuffix('. Connection is not secure')
    try:
        actual=urlsplit(address if re.match('^https?://',address,re.I) else '//'+address)
        scheme=actual.scheme or target.scheme
        default=443 if scheme=='https' else 80
        matches=(host and (actual.hostname or '').removeprefix('www.')==host.removeprefix('www.')
                 and scheme==target.scheme and actual.username is None
                 and (actual.port or default)==(target.port or default)
                 and (actual.path or '/')==(target.path or '/') and actual.query==target.query
                 and actual.fragment==target.fragment)
    except ValueError:
        matches=False
    if not matches:
        return '目标站点未确认'
    if any(re.search(r'ERR_[A-Z_]+|No internet|site can.t be reached|无法访问此网站|無法連上這個網站',
                     n.get('text',''),re.I) for n in pages):
        return '网页错误'
    if any(n.get('class','').endswith('ProgressBar') for n in pages):
        return '页面加载中'
    if not any('WebView' in n.get('class','') for n in pages):
        if any(n.get('resId')=='compositor_view_holder' for n in pages):
            return '仅截图，正文待核对'
        return '网页内容未确认'
    if not any(('WebView' in n.get('class','') or n.get('inDocument')) and
               (str(n.get('text','')).strip() or str(n.get('content-desc','')).strip())
               for n in pages):
        return '网页正文为空'
    return '通过'


def observed_region(nodes):
    # Require a labelled result from the page. Do not use the locale, city,
    # timezone or a guessed country as a substitute for the observed region.
    labels = {'country', 'country/region', 'ip country', '国家/地区', '國家/地區'}
    aliases = {'singapore':'SG','hong kong':'HK','新加坡':'SG','香港':'HK'}
    texts = [str(x.get('text','')).strip() for x in nodes if x.get('package')==CHROME and x.get('text')]
    for i, value in enumerate(texts):
        label, sep, v = value.replace('：',':').partition(':')
        if label.lower().strip() not in labels:
            continue
        v = v.strip() if sep and v.strip() else next(iter(texts[i+1:]),'')
        if v.lower() in aliases:return aliases[v.lower()]
        if re.fullmatch('[A-Z]{2}',v):return v
    return ''


def checked_site(device,url,execute,ui_script,path,node=None,expected=''):
    def call(*args):
        return execute(device,*args).strip()
    report={'state':'未完成','err':True}
    try:
        with browser_slot(report):
            report['readySeconds']=wait_chrome(call)
            with watch_chrome(call, report):
                result=_visit(device,url,call,ui_script,node,expected,report)
            result.update(newEvents=report['newEvents'])
            image=result.pop('_image',None)
            if image is not None:
                dest=Path(path)
                with dest.open('xb') as f:f.write(image)
                result['screenshot']=dest.name
            return result
    except Exception as exc:
        return dict(report,state=str(exc) if isinstance(exc,RuntimeError) else type(exc).__name__)


def _visit(device,url,call,ui_script,node,expected,report):
    def window():
        return call('sh','-c','dumpsys window displays |grep mCurrentFocus |head -1')
    def read():
        # A stale tree from a failed UI dump must not authorize a screenshot.
        xml=call('sh','-c',ui_script.replace('dump /data/local/tmp/ui.xml >/dev/null 2>&1','dump /data/local/tmp/ui.xml >/dev/null 2>&1 || exit 1'))
        nodes=site_nodes(xml)
        if not nodes:raise RuntimeError('无法读取界面，未采信截图')
        return nodes
    def inspect():
        return stable_ui(window,read)
    def failure(reason):
        return dict(report,state=reason)
    cold=not call('pidof',CHROME)
    call('am','start','-W','-a','android.intent.action.VIEW','-d',url,'-p',CHROME)
    pid=call('pidof',CHROME)
    if not pid.isdecimal():return failure('启动失败')
    # External pages have no local callback. Give a cold launch a
    # quiet interval, then require stable focus before a costly UI dump.
    if cold:time.sleep(10)
    start=time.monotonic()
    stable=0
    last='未就绪'
    while time.monotonic()-start<95:
        time.sleep(2)
        if not stable:
            current=check_window(window())
            if call('pidof',CHROME)!=pid:return failure('进程退出或变化')
            if not current or 'mCurrentFocus=null' in current:continue
        focus,nodes=inspect()
        last=site_state(focus,nodes,url,pid,call('pidof',CHROME))
        if last in ('进程退出或变化','网页错误'):return failure(last)
        if last=='权限或对话框遮挡':
            if chrome_intro(focus,nodes) and not report.get('introClosed') and window()==focus:
                stable=0
                call('input','keyevent','KEYCODE_BACK')
                report['introClosed']=True
                continue
            return failure(last)
        if 'FirstRun' in focus and CHROME+'/' in focus:
            for n in nodes:
                if n.get('package')!=CHROME or n.get('clickable')!='true':continue
                if n.get('text') not in ('Stay signed out','No thanks','保持登出狀態','不用了，謝謝'):continue
                xy=re.findall(r'\d+',n.get('bounds',''))
                if len(xy)==4 and window()==focus:
                    x,y,u,v=map(int,xy)
                    call('input','tap',str((x+u)//2),str((y+v)//2))
                    break
        if last=='目标站点未确认' and 'ChromeTabbedActivity' in focus and not report.get('reopened'):
            report['reopened']=True
            call('am','start','-W','-a','android.intent.action.VIEW','-d',url,'-p',CHROME)
        stable=stable+1 if last in ('通过','仅截图，正文待核对') else 0
        if stable<2:continue
        raw=subprocess.run(['/opt/prism-phone/prism-phone-agent','pp-cmdc',
                f'/mmc/pp-data/phones/{device}/ppc/s','--','screencap','-p'],
                timeout=20,capture_output=True)
        if raw.returncode or not valid_png(raw.stdout):return failure('截图无效')
        focus,nodes=inspect()
        state=site_state(focus,nodes,url,pid,call('pidof',CHROME))
        if state not in ('通过','仅截图，正文待核对'):return failure(state)
        if last!='通过':state=last
        region=check_region(node or {},call('getprop','persist.sys.timezone'),observed_region(nodes),expected)
        if expected and region['state']=='review':
            state='地区验收未通过'
        return dict(report,state=state,err=state!='通过',_image=raw.stdout,region=region,chromePid=pid)
    return failure('等待超时' if last=='通过' else last)
