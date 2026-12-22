import os,sys,subprocess as sp,json,re,glob
from pathlib import Path as P
# 用法：python3 build-q1-gms.py 15 16              带商店镜像
#       python3 build-q1-gms.py --plain 15 16      不带商店镜像（同一套补丁，踩坑 #281）
PLAIN='--plain' in sys.argv
def name(v):return 'prism-redroid-mali:%d-%swifi-tel-apps'%(v,'' if PLAIN else 'gms-')
def image(v):
 d=json.loads(sp.check_output(['docker','image','inspect',name(v)]))[0]
 z=d["GraphDriver"]["Data"]
 return d,[P(p) for p in [z['UpperDir']]+z['LowerDir'].split(':')]
def at(l,f):
 for p in l:
  if (p/f).is_file():return p/f

import sys,struct,hashlib
pins={
15:('27637d54bf5c8a3dddec73d4849bc37223c721e334fd736433c258d58b8f59fc','26eacfeacc20c6f32044cdb0d3fdd540bd825bbddca24db0f9b1cd0b258be73a','7f69f57c870dde81b569fdf1ae8c0441d3c399c74a9fd6e86c62029a7e803e10'),
16:('a5501b1f9064bfe64c5480229f2ae70b137cbaf8ebdb0e6e6a1856a3c2cccfc9','0505a8ca10cfa640bc7802fbb00004ee57dc5a7ed1f3bdc93f1d8c49d69c58dd','b4d8bc68a908f05d57582a2ea76b043eada2a6760c2d76ca9afc38758d7d0c01')}
# 不带商店：传感器驱动和 init.rc 的原文件与带商店的逐字节相同，只有镜像 ID 不同。
if PLAIN:
 for v,i in ((15,'7048842456f266d562db0253bde741fa3cd17b5d4c0f2b16f7cc973b690efc50'),(16,'d52e9eef6928028ee9924b960f5cc26365498cf37575a191a299474b27a4197b')):pins[v]=(i,)+pins[v][1:]
hal='vendor/lib64/hw/android.hardware.sensors@2.1-impl.mtk.so'
rc='system/etc/init/hw/init.rc'
front='vendor/etc/permissions/android.hardware.camera.front.xml'
core='vendor/etc/permissions/handheld_core_hardware.xml'
def check(ok,msg):
 if not ok:raise RuntimeError(msg)
def sha(b):return hashlib.sha256(b).hexdigest()
def cmd(*a):return sp.check_output(['docker',*a]).decode().strip()
def build(v):
 d,l=image(v)
 iid,h,r=pins[v]
 check(d['Id']=='sha256:'+iid and d['Config']['Labels']['prism.camera']=='1','wrong image')
 tag=name(v)
 old,new=tag+'-pre-q1r1',tag+'-q1r1'
 if cmd('images','-q',old):check(cmd('inspect','-f','{{.Id}}',old)==d['Id'],'backup conflict')
 check(not cmd('images','-q',new),'candidate exists')
 check(sha(at(l,core).read_bytes())=='8dbd117a8c9a908a65cb43973d8d40504512c0afa1a220404fb14b1e552bf138' and not at(l,front),'camera config')
 so=bytearray(at(l,hal).read_bytes())
 init=at(l,rc).read_bytes()
 check(sha(so)==h and sha(init)==r,'checksums '+sha(so)+' '+sha(init))
 # Both constructors: same elapsedRealtimeNano clock for activation and subsequent samples.
 ins=lambda x:struct.pack('<I',x)
 spots=[m.start() for m in re.finditer(re.escape(ins(0x928c9fe9)),so)]
 check(spots==[0x8100,{15:0x8c84,16:0x8c8c}[v]],'layout')
 for i in spots:
  check(so[i+24:i+28]==ins(0xf2bc4649),'movk')
  so[i:i+4]=ins(0xd2800009)
  so[i+24:i+28]=ins(0xf2a00009)
 blocks=['on property:security.lower_kptr_restrict=%d\n    write /proc/sys/kernel/kptr_restrict 1\n'%x for x in (0,1)]
 blocks+=['on property:sys.sysctl.extra_free_kbytes=*\n    exec'+('_background' if v==16 else '')+' -- /system/bin/extra_free_kbytes.sh $'+'{sys.sysctl.extra_free_kbytes}\n']
 for block in blocks:
  check(init.count(block.encode())==1,'init '+block)
  init=init.replace(block.encode(),b'# Q1: host owns this global sysctl.\n')
 files={rc:init,hal:so,front:b'<permissions>\n    <feature name="android.hardware.camera.front" />\n</permissions>\n'}
 ctx=P('overlay-%s%s'%('plain-' if PLAIN else '',v))
 ctx.mkdir(exist_ok=True)
 for f,b in files.items():
  dst=ctx/'root'/f
  dst.parent.mkdir(parents=True,exist_ok=True)
  dst.write_bytes(b)
 (ctx/'Dockerfile').write_text('FROM '+old+'\nLABEL prism.q1.gmsfix="r1"\nCOPY root/ /\n')
 cmd('tag',d['Id'],old)
 os.environ['DOCKER_BUILDKIT']='0'
 print(cmd('build','--pull=false','--network=none','-t',new,str(ctx))[-180:])
 z=json.loads(cmd('image','inspect',new))[0]
 upper=P(z['GraphDriver']['Data']['UpperDir'])
 check(upper not in l and z['RootFS']['Layers'][:-1]==d['RootFS']['Layers'],'new layer')
 for p in upper.rglob('*'):
  f=str(p.relative_to(upper))
  check(not p.is_symlink() and (p.is_dir() or f in files),'unexpected file '+f)
  a=core if f==front else f
  src=next(q/a for q in l if (q/a).exists())
  key='security.selinux'
  label=os.getxattr(src,key)
  if key not in os.listxattr(p) or os.getxattr(p,key)!=label:os.setxattr(p,key,label)
  check(os.getxattr(p,key)==label and p.stat().st_mode==src.stat().st_mode,'metadata '+f+' '+oct(p.stat().st_mode)+' '+oct(src.stat().st_mode))
 for f,b in files.items():check((upper/f).read_bytes()==b,'output '+f)
 P('candidate%s%d.json'%('-plain-' if PLAIN else '',v)).write_text(json.dumps(dict(id=z['Id'],original=d['Id'],tags=[tag,old,new],hashes={k:sha(b) for k,b in files.items()}),indent=1))
 print(v,z['Id'],'verified')
if __name__=='__main__':
 os.umask(0o022)
 for version in sys.argv[1:]:
  if version!='--plain':build(int(version))
