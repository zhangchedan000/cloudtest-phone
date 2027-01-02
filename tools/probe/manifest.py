"""写最小的二进制 AndroidManifest.xml + 打未签名 APK（不用 aapt）。用法：python3 manifest.py classes.dex 输出.apk"""
import struct, sys, zipfile
dex, out = sys.argv[1:3]
pkg = 'test.qphone.probe'
perms = ('INTERNET ACCESS_NETWORK_STATE ACCESS_WIFI_STATE CHANGE_WIFI_STATE CAMERA RECORD_AUDIO ACCESS_FINE_LOCATION ACCESS_COARSE_LOCATION '
         'BLUETOOTH BLUETOOTH_ADMIN BLUETOOTH_CONNECT BLUETOOTH_SCAN BLUETOOTH_ADVERTISE NFC VIBRATE POST_NOTIFICATIONS READ_PHONE_STATE '
         'READ_CONTACTS READ_CALENDAR READ_MEDIA_IMAGES READ_MEDIA_VIDEO READ_MEDIA_AUDIO ACTIVITY_RECOGNITION WAKE_LOCK USE_BIOMETRIC '
         'RECEIVE_BOOT_COMPLETED NEARBY_WIFI_DEVICES MODIFY_AUDIO_SETTINGS QUERY_ALL_PACKAGES WRITE_CONTACTS GET_ACCOUNTS '
         'FOREGROUND_SERVICE FOREGROUND_SERVICE_DATA_SYNC USE_EXACT_ALARM').split()
# 前几个字符串的下标要和资源号表一一对应
attrs = [('name', 0x01010003), ('exported', 0x01010010), ('minSdkVersion', 0x0101020c), ('targetSdkVersion', 0x01010270),
         ('versionCode', 0x0101021b), ('permission', 0x01010006), ('label', 0x01010001), ('foregroundServiceType', 0x01010599)]
strings = [a for a, _ in attrs]
def enc(f, *v): return struct.pack('<' + f, *v)
def chunk(t, h, b): return enc('HHI', t, 8 + len(h), 8 + len(h) + len(b)) + h + b
def idx(s):
    if s is None: return 0xffffffff
    if s not in strings: strings.append(s)
    return strings.index(s)
uri = 'http://schemas.android.com/apk/res/android'
ns = enc('II', idx('android'), idx(uri))
def node(t, b): return chunk(t, enc('II', 1, idx(None)), b)
xml = node(0x100, ns)
def op(k, **a):
    global xml
    body = b''
    rid = dict(attrs)
    # 属性要按资源号从小到大排，不然系统读不到后面的（踩过：service 的 permission 被当成没写）
    for name, v in sorted(a.items(), key=lambda it: (rid.get(it[0], 0), idx(it[0]))):
        kind = 18 if type(v) == bool else 16 if type(v) == int else 3
        val = idx(v) if kind == 3 else (0xffffffff if v is True else 0) if kind == 18 else int(v)
        body += enc('IIIHBBI', idx(None if name == 'package' else uri), idx(name), val if kind == 3 else idx(None), 8, 0, kind, val)
    xml += node(0x102, enc('IIHHHHHH', idx(None), idx(k), 20, 20, len(a), 0, 0, 0) + body)
def cl(k):
    global xml
    xml += node(0x103, enc('II', idx(None), idx(k)))
def single(k, **a): op(k, **a); cl(k)
op('manifest', package=pkg, versionCode=1)
single('uses-sdk', minSdkVersion=29, targetSdkVersion=34)
for p in perms: single('uses-permission', name='android.permission.' + p)
op('application', label='PPProbe')
single('activity', name=pkg + '.Probe', exported=True)
single('service', name=pkg + '.Probe$Job', exported=False, permission='android.permission.BIND_JOB_SERVICE')
single('service', name=pkg + '.Probe$Fgs', exported=False, foregroundServiceType=1)
cl('application'); cl('manifest')
xml += node(0x101, ns)
sdata = b''; offs = b''
for s in strings:
    offs += enc('I', len(sdata)); sdata += enc('H', len(s)) + s.encode('utf-16le') + b'\x00\x00'
sdata += bytes((-len(sdata)) % 4)
pool = chunk(1, enc('IIIII', len(strings), 0, 0, 28 + len(offs), 0), offs + sdata)
ids = chunk(0x180, b'', b''.join(enc('I', r) for _, r in attrs))
with zipfile.ZipFile(out, 'w') as z:
    z.writestr('AndroidManifest.xml', chunk(3, b'', pool + ids + xml))
    z.write(dex, 'classes.dex')
