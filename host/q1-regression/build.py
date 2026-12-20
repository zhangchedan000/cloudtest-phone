import struct,zipfile,sys
plain=sys.argv[1:]==['--chart']
if sys.argv[1:] and not plain:raise SystemExit('usage: build.py [--chart]')
package='test.qphone.chart' if plain else 'test.qphone.qa'
def enc(fmt,*vals):return struct.pack('<'+fmt,*vals)
def chunk(t,h,b):return enc('HHI',t,8+len(h),8+len(h)+len(b))+h+b
strings=['name','exported','minSdkVersion','targetSdkVersion','versionCode','debuggable']
def idx(s):
 if s is None:return 0xffffffff
 if s not in strings:strings.append(s)
 return strings.index(s)
uri="http://schemas.android.com/apk/res/android"
ns=enc('II',idx('android'),idx(uri))
def node(t,b):return chunk(t,enc('II',1,idx(None)),b)
xml=node(0x100,ns)
def op(k,**args):
 global xml
 attr=b''
 for a,v in sorted(args.items(),key=lambda item:idx(item[0])):
  kind=18 if type(v)==bool else 16 if type(v)==int else 3
  val=idx(v) if kind==3 else int(v)
  attr+=enc('IIIHBBI',idx(None if a=='package' else uri),idx(a),val if kind==3 else idx(None),8,0,kind,val)
 xml+=node(0x102,enc('IIHHHHHH',idx(None),idx(k),20,20,len(args),0,0,0)+attr)
def cl(k):
 global xml
 xml+=node(0x103,enc('II',idx(None),idx(k)))
def single(k,**kw):op(k,**kw);cl(k)
op('manifest',package=package,versionCode=1)
single('uses-sdk',minSdkVersion=29,targetSdkVersion=34)
for k in [] if plain else 'CAMERA RECORD_AUDIO BLUETOOTH_CONNECT BLUETOOTH_SCAN BLUETOOTH_ADVERTISE ACTIVITY_RECOGNITION NFC'.split():single('uses-permission',name='android.permission.'+k)
op('application')
op('activity',name=package+('.Chart' if plain else '.Main'),exported=True)
cl('activity');cl('application');cl('manifest')
xml+=node(0x101,ns)
sdata=b'';offs=b''
for s in strings:
 offs+=enc('I',len(sdata))
 sdata+=enc('H',len(s))+s.encode('utf-16le')+b'\x00\x00'
sdata+=bytes((-len(sdata))%4)
pool=chunk(1,enc('IIIII',len(strings),0,0,28+len(offs),0),offs+sdata)
ids=chunk(0x180,b'',enc('IIIIII',0x01010003,0x01010010,0x0101020c,0x01010270,0x0101021b,0x0101000f))
with zipfile.ZipFile('probe-unsigned.apk','w') as z:
 z.writestr('AndroidManifest.xml',chunk(3,b'',pool+ids+xml))
 z.write('classes.dex')
