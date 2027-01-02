#!/usr/bin/env python3
# 功能体检（在 Q1 板子上跑，root）：开临时机 → 用管理页同一个接口装探针 → App 角度 35 项 + 系统角度检查 → 收结果 → 删机。
# 只动自己建的「临时测试-探针…」，不碰别的手机。
# 用法：python3 run-q1.py <仓库提交号> <pp-probe.apk 的 sha256> [机型序号，如 0,2] [--keep] [--set-location]
# 机型 3 台一批：一批开机 → 逐台跑 → 删掉，再开下一批（--keep 时最后一批留着）
#   结果在 /mmc/pp-deploy/probe/：log.txt（摘要）、<手机>-app.json（探针）、<手机>-sys.json（系统角度）
# 全部开机装好以后，一台一台跑探针（等板子负载降下来），帧率、CPU、录音这些才不被别的手机开机拖慢。
import json, os, re, subprocess, sys, threading, time, urllib.request
D = '/mmc/pp-deploy/probe'
os.makedirs(D, exist_ok=True)
LOG = open(D + '/log.txt', 'w', buffering=1); lk = threading.Lock()
def log(*a):
    with lk: print(time.strftime('%H:%M:%S'), *a, file=LOG)
def run(c, t=300): return subprocess.run(c, shell=True, capture_output=True, text=True, timeout=t).stdout.strip()
C, SHA = sys.argv[1:3]
APK = D + '/pp-probe.apk'
if not os.path.exists(APK) or run(f'sha256sum {APK}').split()[0] != SHA:
    run(f'curl -sfL -m 120 -o {APK} https://gcore.jsdelivr.net/gh/zhangchedan000/cloudtest-phone@{C}/tools/probe/pp-probe.apk')
    if run(f'sha256sum {APK}').split()[:1] != [SHA]: log('探针下载或校验失败'); sys.exit(1)
TOK = re.search(r'PP_TOKEN="?([^"\n]+)', open('/etc/conf.d/prism-phone-agent').read()).group(1)
def api(m, p, body=None, t=60):
    q = urllib.request.Request('http://127.0.0.1:8099/api' + p, method=m, data=json.dumps(body).encode() if body is not None else None, headers={'Authorization': 'Bearer ' + TOK, 'Content-Type': 'application/json'})
    try:
        with urllib.request.urlopen(q, timeout=t) as f: return json.loads(f.read() or b'{}')
    except urllib.error.HTTPError as e: return {'error': e.read().decode()[:300]}
    except Exception as e: return {'error': str(e)}
def phones():
    l = api('GET', '/phones'); l = l.get('phones', l) if isinstance(l, dict) else l
    return l if isinstance(l, list) else []
def X(p, s, t=60):
    try: return subprocess.run(['/opt/prism-phone/prism-phone-agent', 'pp-cmdc', f'/mmc/pp-data/phones/{p}/ppc/s', '--', 'sh', '-c', s], capture_output=True, timeout=t).stdout.decode('utf-8', 'replace').strip()
    except Exception as e: return f'ERR {e}'
PLAN = [(16, 'google-pixel-9-pro', True), (15, 'xiaomi-13t', True), (16, 'nothing-phone-2a', False),
        (15, 'samsung-sm-s921b', True), (16, 'oppo-pkb110', True), (15, 'redmi-note-13-pro-plus', False),
        (16, 'samsung-sm-f7660', False), (15, 'vivo-v2307a', False), (15, 'xiaomi-12t', True)]
if len(sys.argv) > 3 and not sys.argv[3].startswith('--'): PLAN = [PLAN[int(i)] for i in sys.argv[3].split(',')]
used = {x.get('proxyId') for x in phones()}
px = api('GET', '/proxies'); px = px.get('proxies', px) if isinstance(px, dict) else px
free = sorted([x for x in px if (x.get('check') or {}).get('ok') and x['id'] not in used and x['check'].get('country') == 'HK'], key=lambda x: x['check'].get('latencyMs') or 9999)
log('管家', run('/opt/prism-phone/prism-phone-agent -version'), '空闲香港节点', len(free))
R = {}
GO = threading.Lock()
def create(batch, base):
    ids = []
    for i, ((v, m, g), n) in enumerate(zip(batch, free[:len(batch)])):
        k = base + i + 1
        q = api('POST', '/phones', {'name': f'临时测试-探针{k}', 'modelId': m, 'androidVersion': v, 'proxyId': n['id'], 'groupId': '', 'gapps': g})
        if 'id' in q: ids.append(q['id']); R[q['id']] = f'探针{k}-{m}-A{v}-' + ('商店' if g else '无商店')
        else: log('建机失败', m, q)
    return ids
PERMS = ('CAMERA RECORD_AUDIO ACCESS_FINE_LOCATION ACCESS_COARSE_LOCATION BLUETOOTH_CONNECT BLUETOOTH_SCAN BLUETOOTH_ADVERTISE POST_NOTIFICATIONS '
         'READ_PHONE_STATE READ_CONTACTS WRITE_CONTACTS GET_ACCOUNTS READ_CALENDAR READ_MEDIA_IMAGES READ_MEDIA_VIDEO READ_MEDIA_AUDIO ACTIVITY_RECOGNITION NEARBY_WIFI_DEVICES').split()
SERVICES = ('activity package window input input_method power sensorservice media.camera media.audio_flinger media.audio_policy media.player media.extractor mount '
            'location nfc bluetooth_manager wifi connectivity netd phone isub telephony.registry vibrator_manager batterystats battery clipboard jobscheduler alarm '
            'notification statusbar display SurfaceFlinger gpu gfxinfo media.resource_manager android.system.keystore2.IKeystoreService/default textservices '
            'accessibility account content user appops usagestats deviceidle thermalservice dropbox webviewupdate biometric '
            'media_session audio wallpaper uimode autofill credential role permission permissionmgr').split()
def syscheck(p):
    s = {}
    s['services'] = X(p, 'for x in ' + ' '.join(SERVICES) + '; do service check $x | grep -q "not found" && echo $x; done', 90).split()
    s['restarting'] = X(p, "getprop | grep -E '^\\[init\\.svc\\.' | grep -vE 'running|stopped'")
    s['stoppedCore'] = X(p, "for x in surfaceflinger servicemanager hwservicemanager vold netd zygote zygote_secondary audioserver cameraserver media mediaextractor keystore2 gatekeeperd; do v=$(getprop init.svc.$x); [ -n \"$v\" ] && [ \"$v\" != running ] && echo $x=$v; done")
    s['crashCount'] = X(p, 'logcat -d -b crash | grep -cE "FATAL EXCEPTION|Fatal signal"')
    s['crashWho'] = X(p, 'logcat -d -b crash | grep -oE "Process: [^,]+|Fatal signal [0-9]+ .*>>> [^ ]+" | sed "s/.*>>> //" | sort | uniq -c | sort -rn | head -8')
    s['anr'] = X(p, 'ls /data/anr 2>/dev/null; logcat -d -b events | grep -oE "am_anr: \\[[^]]*" | cut -d, -f3 | sort | uniq -c')
    s['tombstones'] = X(p, 'ls /data/tombstones 2>/dev/null | grep -vc pb')
    s['avcDenied'] = X(p, "logcat -d -b all | grep 'avc:  denied' | grep -oE 'scontext=u:r:[a-z0-9_]+|tcontext=u:object_r:[a-z0-9_]+|\\{ [a-z_ ]+ \\}' | paste - - - | sort | uniq -c | sort -rn | head -10")
    s['errTags'] = X(p, "logcat -d -b main,system '*:E' | sed -E 's/^.{31}[EF] ([^:]+):.*/\\1/' | sed 's/ *$//' | sort | uniq -c | sort -rn | head -15")
    s['recorderLog'] = X(p, "logcat -d | grep -iE 'MediaRecorder|StagefrightRecorder|MPEG4Writer|CameraSource|Camera3-|CCodec|GraphicBufferSource|MediaCodec|Codec2|C2[A-Z]' | grep -E ' [EF] ' | sed -E 's/^.{31}//' | sort | uniq -c | sort -rn | head -25")
    s['errTotal'] = X(p, "logcat -d -b main,system '*:E' | wc -l")
    s['verityErr'] = X(p, "logcat -d | grep -c 'verity-protect'")
    s['deviceConfigDenied'] = X(p, "logcat -d | grep -c 'mutate flag'")
    s['atomicErr'] = X(p, "logcat -d -b main,system '*:E' | grep -E 'ResilientAtomicFile|AccessPersistence' | sed -E 's/^.{31}//' | sort | uniq -c | sort -rn | head -4 | cut -c1-260")
    s['docker'] = run(f"docker inspect -f 'cpus={{{{.HostConfig.NanoCpus}}}} quota={{{{.HostConfig.CpuQuota}}}} set={{{{.HostConfig.CpusetCpus}}}} mem={{{{.HostConfig.Memory}}}}' pp-{p}")
    s['topCpu'] = X(p, 'top -b -n1 -q -o %CPU,ARGS -s 1 | head -8')
    s['load'] = X(p, 'cat /proc/loadavg')
    s['meminfo'] = X(p, "dumpsys meminfo | grep -E 'Total RAM|Free RAM|Used RAM|Lost RAM' | sed 's/(.*//'")
    s['lmk'] = X(p, "logcat -d -b events | grep -c am_kill")
    s['touchscreen'] = X(p, "dumpsys input | grep -cE 'Sources: .*TOUCHSCREEN'")
    s['screencapBytes'] = X(p, 'screencap -p | wc -c')
    s['screenrecordBytes'] = X(p, 'rm -f /data/local/tmp/pr.mp4; screenrecord --time-limit 3 /data/local/tmp/pr.mp4 >/dev/null 2>&1; stat -c %s /data/local/tmp/pr.mp4 2>/dev/null; rm -f /data/local/tmp/pr.mp4', 30)
    s['thermal'] = X(p, "dumpsys thermalservice | grep -m1 -A2 'Current temperatures' | tail -2 | cut -c1-160")
    s['audioFlinger'] = X(p, "dumpsys media.audio_flinger | grep -E 'Output thread|Input thread|Standby:|Sample rate' | head -8")
    s['vibrations'] = X(p, "dumpsys vibrator_manager | grep -cE 'test.qphone.probe'")
    s['gmsVer'] = X(p, "dumpsys package com.google.android.gms | grep -m1 versionName")
    s['playVer'] = X(p, "dumpsys package com.android.vending | grep -m1 versionName")
    s['date'] = X(p, 'date +%s'); s['boardDate'] = str(int(time.time()))
    s['props'] = X(p, "getprop ro.build.fingerprint; getprop persist.sys.timezone; getprop persist.sys.locale; getprop sys.boot_completed; getprop ro.product.model")
    s['storage'] = X(p, 'df -h /data /sdcard 2>/dev/null | tail -2')
    s['netstat'] = X(p, "dumpsys connectivity | grep -oE 'NetworkAgentInfo.{0,60}|VALIDATED|PARTIAL_CONNECTIVITY|CAPTIVE' | head -4")
    s['bt'] = X(p, "dumpsys bluetooth_manager | grep -E 'enabled:|state:|name:' | head -4")
    s['nfc'] = X(p, "dumpsys nfc | grep -iE 'mState|state=|enabled' | head -3")
    s['rotation'] = rotate(p)
    return s
def rotate(p):
    a = X(p, 'settings get system accelerometer_rotation; settings get system user_rotation').split()
    out = []
    for r in (1, 0):
        X(p, f'cmd window user-rotation lock {r}'); time.sleep(1.5)
        out.append(X(p, "dumpsys window displays | grep -m1 -oE 'mCurrentRotation=[^ ]+|mRotation=[0-9]'") + ' ' + X(p, 'wm size | tail -1'))
    if len(a) == 2:
        if a[0] == '1': X(p, 'cmd window user-rotation free')
        else: X(p, f'cmd window user-rotation lock {a[1]}')
    return out
def one(p):
    n = R[p]; s = time.time(); q = api('POST', f'/phones/{p}/start', t=900)
    if q.get('error'): log(n, '开机失败', q); return
    while time.time() - s < 600 and X(p, 'getprop sys.boot_completed', 8) != '1': time.sleep(3)
    boot = time.time() - s; v = {}
    while time.time() - s < 700:
        v = next((x for x in phones() if x['id'] == p), {})
        if (v.get('settings') or {}).get('state') in ('applied', 'failed'): break
        time.sleep(3)
    log(n, '开机 %.0f 秒，设置 %s' % (boot, (v.get('settings') or {}).get('state')))
    time.sleep(60)  # 让谷歌服务、开机任务先跑完
    X(p, 'input keyevent WAKEUP; wm dismiss-keyguard; settings put system screen_off_timeout 1800000')
    t = time.time()
    r = run(f"curl -s -m 180 -H 'Authorization: Bearer {TOK}' -F 'file=@{APK};filename=pp-probe.apk' http://127.0.0.1:8099/api/phones/{p}/apk", 200)
    log(n, '管理页装 APK %.1f 秒' % (time.time() - t), r[:120])
    for pm in PERMS: X(p, f'pm grant test.qphone.probe android.permission.{pm} 2>/dev/null', 15)
    crash0 = X(p, 'logcat -d -b crash | grep -cE "FATAL EXCEPTION|Fatal signal"')
    if '--set-location' in sys.argv: api('POST', f'/phones/{p}/location', {'lat': 22.2855, 'lng': 114.1577})  # 默认不设：验证管家按代理国家给的默认位置
    with GO:
        w0 = time.time()
        while True:
            l = float(open('/proc/loadavg').read().split()[0])
            if l < 4 or time.time() - w0 > 240: break
            time.sleep(5)
        log(n, '开始跑探针，板子负载', l)
        X(p, 'am start -W -n test.qphone.probe/.Probe', 30)
        t = time.time(); res = {}
        while time.time() - t < 480:
            time.sleep(8)
            raw = X(p, 'cat /data/data/test.qphone.probe/files/probe.json 2>/dev/null', 20)
            try: res = json.loads(raw)
            except Exception: continue
            if res.get('_done'): break
        log(n, '探针跑完 %.0f 秒，完成=%s，项数 %d' % (time.time() - t, res.get('_done'), len(res)))
        json.dump(res, open(f'{D}/{p}-app.json', 'w'), ensure_ascii=False, indent=1)
        sysr = syscheck(p)
        sysr['probeAlive'] = X(p, 'pidof test.qphone.probe'); sysr['crashBefore'] = crash0
        json.dump(sysr, open(f'{D}/{p}-sys.json', 'w'), ensure_ascii=False, indent=1)
        bad = {k: v.get('ok') for k, v in res.items() if isinstance(v, dict) and v.get('ok') != 'ok'}
        log(n, '没过的项：', bad or '无', '| 系统缺的服务', sysr['services'], '| 崩溃', crash0, '→', sysr['crashCount'])
def safe(p):
    try: one(p)
    except Exception:
        import traceback; log(R[p], '脚本出错', traceback.format_exc()[-800:])
for b in range(0, len(PLAN), 3):
    last = b + 3 >= len(PLAN)
    ids = create(PLAN[b:b + 3], b)
    th = [threading.Thread(target=safe, args=(p,)) for p in ids]
    for t in th: t.start(); time.sleep(20)
    [t.join() for t in th]
    json.dump(R, open(f'{D}/names.json', 'w'), ensure_ascii=False)
    if '--keep' not in sys.argv or not last:
        th = [threading.Thread(target=api, args=('POST', f'/phones/{p}/stop', None, 150)) for p in ids]; [t.start() for t in th]; [t.join() for t in th]
        for p in ids: log('删除', R[p], api('DELETE', f'/phones/{p}', t=120))
log('DONE')
