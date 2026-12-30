"""Build native IPKs and an apk-tools v3 build directory from verified MimoX tarballs.
Run python native.py INPUT OUTPUT REVISION, then sh build.sh inside OUTPUT on
Linux with APK and KEY set to apk-tools (mkpkg enabled) and the signing key.
"""
import sys
import tarfile,io,re
from pathlib import Path
def bundle(data):
 buf=io.BytesIO()
 with tarfile.open(fileobj=buf,mode='w:gz',compresslevel=1) as out:
  for folder in sorted({s.as_posix() for path in data for s in Path(path).parents if str(s)!='.'}):
   d=tarfile.TarInfo('./'+folder+'/')
   d.mode=493;d.type=tarfile.DIRTYPE;out.addfile(d)
  for name,(val,mode) in data.items():
   m=tarfile.TarInfo('./'+name)
   m.mode=mode;m.size=len(val)
   out.addfile(m,io.BytesIO(val))
 return buf.getvalue()

source,dest,rev=sys.argv[1:]
assert rev.isdecimal()
dest=Path(dest)
dest.mkdir(exist_ok=True,parents=True)
shell=['#!/bin/sh','set -eu','cd "$(dirname "$0")"','umask 022']
names=['mimox-controlplane','mimox-gateway','luci-app-mimox']
dependencies=['','mimox-controlplane firewall4 nftables-json','mimox-controlplane luci-base rpcd jshn']
post="""#!/bin/sh
[ -n "$IPKG_INSTROOT" ] && exit 0
. /lib/functions.sh
group_exists mimox || group_add mimox 4269 || exit 1
user_exists mimox || user_add mimox 4269 4269 mimox /etc/mimox /bin/false || exit 1
/etc/init.d/mimox enable
/etc/init.d/mimox start
"""
pre="""#!/bin/sh
[ -n "$IPKG_INSTROOT" ] && exit 0
awk -F: '($1=="mimox" && ($3!=4269 || (NF>4 && $4!=4269))) || ($3==4269 && $1!="mimox") {exit 1}' /etc/passwd /etc/group || exit 1
[ ! -x /etc/init.d/mimox ] || /etc/init.d/mimox stop || :
"""
stop="""#!/bin/sh
[ -n "$IPKG_INSTROOT" ] && exit 0
/etc/init.d/mimox stop || :
[ "$1" = upgrade ] || /etc/init.d/mimox disable
"""
gw="""#!/bin/sh
[ -n "$IPKG_INSTROOT" ] && exit 0
if [ "$(uci -q get mimox.main.gateway_enabled)" = 1 ]; then
 /etc/init.d/mimox restart
fi
exit 0
"""
reload="""#!/bin/sh
[ -n "$IPKG_INSTROOT" ] || /etc/init.d/rpcd reload
exit 0
"""
def recipe(name,section):
 s=(Path(__file__).parent/name/'Makefile').read_text(encoding='utf8')
 return s.split('define Package/'+name+'/'+section+'\n')[1].split('endef')[0].replace('$$','$')
scripts=[dict(preinst=pre,postinst=post,prerm=stop),
 dict(postinst=gw,prerm='#!/bin/sh\n[ "$1" != upgrade ] || exit 0\n'+recipe(names[1],'prerm')),
 dict(postinst=reload,postrm=recipe(names[2],'postrm'))]
for arch,apkarch,ipkarch in [('amd64','x86_64','x86_64'),('arm64','aarch64_generic','aarch64_generic')]:
 with tarfile.open(Path(source)/f'MimoX-3.1.1-OpenWrt-{arch}.tar.gz') as pkg:
  entries={d[1:]:(pkg.extractfile(s).read(),int(m,8)) for s,d,m in re.findall(r'^(\S+)\s+(/\S+)\s+(\d+)$',pkg.extractfile('INSTALL.txt').read().decode(),re.M)}
 assert len(entries)==23
 for i,name in enumerate(names):
  def owner(path):
   if path.startswith(('usr/bin/','etc/init.d/','etc/config/')):return 0
   if path.startswith(('usr/libexec/mimox/','etc/hotplug.d/','usr/share/nftables.d/')):return 1
   return 2
  data={k:v for k,v in entries.items() if owner(k)==i}
  assert all(not k.startswith('/') and '..' not in k for k in data)
  base=name+'-'+arch
  deps=dependencies[i]
  ctl=f"""Package: {name}
Version: 3.1.1-{rev}
Architecture: {ipkarch}
Section: net
Maintainer: MimoX local build
Description: MimoX {name} for OpenWrt
License: GPL-3.0-only
Installed-Size: {sum(len(v[0]) for v in data.values())}
"""
  if deps:ctl+='Depends: '+', '.join(deps.split())+'\n'
  files={'control':(ctl.encode(),420)}
  if i==0:files['conffiles']=(b'/etc/config/mimox\n',420)
  args=[]
  for key,script in scripts[i].items():
   files[key]=(script.encode(),493)
   (dest/(base+'.'+key)).write_bytes(script.encode())
   hook={'preinst':'pre-install','postinst':'post-install','prerm':'pre-deinstall','postrm':'post-deinstall'}[key]
   args+=['--script',hook+':'+base+'.'+key]
   if key in ('preinst','postinst'):args+=['--script',hook.replace('install','upgrade')+':'+base+'.'+key]
  payload=bundle(data)
  (dest/f'{name}_3.1.1-{rev}_{ipkarch}.ipk').write_bytes(bundle({'debian-binary':(b'2.0\n',420),'control.tar.gz':(bundle(files),420),'data.tar.gz':(payload,420)}))
  (dest/(base+'.tgz')).write_bytes(payload)
  depinfo=f' -I "depends:{deps}"' if deps else ''
  shell+= [f'mkdir {base}',f'tar -xzf {base}.tgz -C {base}',
   f'"$APK" --sign-key "$KEY" mkpkg -I name:{name} -I version:3.1.1-r{rev} -I arch:{apkarch} -I license:GPL-3.0-only -I description:{name} {depinfo} '+
   ' '.join(args)+f' --files {base} -o {name}-3.1.1-r{rev}-{apkarch}.apk']
(dest/'build.sh').write_text('\n'.join(shell)+'\n',encoding='utf8',newline='\n')
