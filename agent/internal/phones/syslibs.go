package phones

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// 系统共享库名（getSystemSharedLibraryNames / pm list libraries）照真机（2026-12-02，学魔云腾）。
// 我们镜像默认只报 16 个光秃 AOSP 库，真机有 80~150 个（厂商库、qcom 库、.so、.jar……）。App 拿库清单
// 和机型一对就露馅。魔云腾机型包录了真机的 systemLib.json（systemSharedLibraryNames），我们照着补。
//
// 怎么注入（板子实测验证，踩坑 #194）：
//   - 安卓开机时 PackageManager 扫 /system/etc/permissions、/vendor、/product 等目录的权限 XML 里的
//     `<library name="X" file="/路径.jar" />`，把 name 登记进 getSystemSharedLibraryNames。
//   - 关键：name 随便填（连 "libOpenCL.so" 这种都行），file 只要**真实存在**即可（不用是真库）——
//     我们让 file 指向镜像里一定有的 /system/framework/framework.jar。
//   - 必须放在 /system/etc/permissions（vendor 目录的 <library> 不被登记，实测）。
//   - 开机前就位：容器 create 之后 start 之前 docker cp 进去（/system 容器上层可写，开机扫到）。
//   - **只加「基线里没有的新名」**：重复声明镜像已有/必需库会让 PackageManagerService.getRequiredSharedLibrary
//     崩溃、system_server 开机循环（实测血的教训）。基线 = 镜像权限 XML 里已声明的 + 一份标准 AOSP/APEX 兜底。

// sysLibFile <library> 的 file 指向——镜像里一定存在的 jar（只需存在，不会被加载）。
const sysLibFile = "/system/framework/framework.jar"

// sysLibInjected 注入文件在容器里的路径。
const sysLibInjected = "/system/etc/permissions/pp-syslibs.xml"

// stdSysLibs 标准 AOSP/APEX 系统库名：这些不写在 /system/etc/permissions 的 <library> 里（来自 APEX / 框架内置），
// 但已经在 getSystemSharedLibraryNames 里。真机清单里也有它们，重复声明会触发 getRequiredSharedLibrary 崩溃，
// 所以一律排除。宁可多列（多排一个只是少补一个，不会出错），覆盖各镜像（plain / gms / 带拨号 apps）的差异。
var stdSysLibs = map[string]bool{
	"android": true, "android.ext.adservices": true, "android.ext.services": true, "android.ext.shared": true,
	"android.hidl.base-V1.0-java": true, "android.hidl.manager-V1.0-java": true, "android.hidl.memory@1.0-java": true,
	"android.net.ipsec.ike": true, "android.test.base": true, "android.test.mock": true, "android.test.runner": true,
	"android.test.base.impl": true, "android.hidl.base-V1.0-java.impl": true,
	"com.android.cts.ctsshim.shared_library": true, "com.android.future.usb.accessory": true,
	"com.android.location.provider": true, "com.android.media.remotedisplay": true, "com.android.mediadrm.signer": true,
	"com.android.nfc_extras": true, "com.google.android.dialer.support": true, "com.google.android.gms": true,
	"javax.obex": true, "org.apache.http.legacy": true,
}

// imageSysLibNames 镜像各权限目录里已声明的 <library name=>（缓存在 imageCacheDir/syslib-baseline）。
func (s *Service) imageSysLibNames(ctx context.Context, image string) (map[string]bool, error) {
	hwModulesMu.Lock()
	defer hwModulesMu.Unlock()
	dir, err := s.imageCacheDir(ctx, image)
	if err != nil {
		return nil, err
	}
	perm := filepath.Join(dir, "syslib-perms")
	if !fileExists(filepath.Join(perm, ".done")) {
		cid, err := s.run.Run(ctx, "docker", "create", image, "/system/bin/sh")
		if err != nil {
			return nil, err
		}
		cid = strings.TrimSpace(cid)
		defer s.run.Run(ctx, "docker", "rm", cid) //nolint:errcheck
		_ = os.RemoveAll(perm)
		_ = os.MkdirAll(perm, 0o755)
		// 各分区的权限目录都抠出来（有的拷不到不报错，跳过）。
		for i, src := range []string{
			"/system/etc/permissions", "/vendor/etc/permissions", "/product/etc/permissions",
			"/system_ext/etc/permissions", "/system/framework",
		} {
			_, _ = s.run.Run(ctx, "docker", "cp", cid+":"+src, filepath.Join(perm, fmt.Sprint(i)))
		}
		_ = os.WriteFile(filepath.Join(perm, ".done"), nil, 0o644)
	}
	names := map[string]bool{}
	// 解析权限 XML 里的 <library name=>
	_ = filepath.Walk(perm, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".xml") {
			return nil
		}
		if b, e := os.ReadFile(p); e == nil {
			parseLibraryNames(b, names)
		}
		return nil
	})
	return names, nil
}

// parseLibraryNames 抠权限 XML 里 <library name="X"> 的 X。
func parseLibraryNames(b []byte, into map[string]bool) {
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		tok, err := d.Token()
		if err != nil {
			return
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "library" {
			continue
		}
		for _, a := range se.Attr {
			if a.Name.Local == "name" && a.Value != "" {
				into[a.Value] = true
			}
		}
	}
}

// validSysLibName 库名允许的字符（防注入坏 XML / 怪字符）：真机库名都是 包名/.so/.jar 这类。
func validSysLibName(n string) bool {
	n = strings.TrimSpace(n)
	if n == "" || len(n) > 200 {
		return false
	}
	for _, r := range n {
		if r <= ' ' || r == '"' || r == '<' || r == '>' || r == '&' || r == '\'' {
			return false
		}
	}
	return true
}

// planSysLibs 真机库清单里「基线（镜像已声明 + 标准兜底）没有的」那些新名（排序、去重、过滤非法名）。
func planSysLibs(real []string, baseline map[string]bool) []string {
	seen := map[string]bool{}
	var add []string
	for _, n := range real {
		n = strings.TrimSpace(n)
		if !validSysLibName(n) || stdSysLibs[n] || baseline[n] || seen[n] {
			continue
		}
		seen[n] = true
		add = append(add, n)
	}
	return add
}

// sysLibsXML 生成权限 XML：每个新库名一条 <library name="X" file="framework.jar" />。
func sysLibsXML(add []string) []byte {
	var b bytes.Buffer
	b.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<permissions>\n")
	for _, n := range add {
		fmt.Fprintf(&b, "    <library name=\"%s\" file=\"%s\" />\n", xmlEscape(n), sysLibFile)
	}
	b.WriteString("</permissions>\n")
	return b.Bytes()
}

// injectSysLibs 机型录了真机库清单时，在容器 create 之后 start 之前把权限 XML 注入进去。
// 尽力而为：失败只记日志、照镜像原样开机（库清单还是默认 16 个），不挡开机。
func (s *Service) injectSysLibs(ctx context.Context, id, image string, m *Model) {
	if m == nil || len(m.SystemLibs) == 0 {
		return
	}
	baseline, err := s.imageSysLibNames(ctx, image)
	if err != nil {
		log.Printf("手机 %s：读镜像基线库名失败，系统库照镜像：%v", id, err)
		baseline = map[string]bool{}
	}
	add := planSysLibs(m.SystemLibs, baseline)
	if len(add) == 0 {
		return
	}
	dir := filepath.Join(s.phoneDir(id), "syslibs")
	_ = os.MkdirAll(dir, 0o755)
	local := filepath.Join(dir, "pp-syslibs.xml")
	if err := os.WriteFile(local, sysLibsXML(add), 0o644); err != nil {
		log.Printf("手机 %s：写 syslibs XML 失败：%v", id, err)
		return
	}
	name := containerName(id)
	if out, err := s.run.Run(ctx, "docker", "cp", local, name+":"+sysLibInjected); err != nil {
		log.Printf("手机 %s：注入系统库清单失败（照镜像默认）：%v %s", id, err, out)
		return
	}
	s.labelInjectedSysEtc(ctx, name)
	log.Printf("手机 %s：注入系统库清单 +%d（基线外新名）", id, len(add))
}

// labelInjectedSysEtc 修复注入 pp-syslibs.xml 造成的 /system/etc SELinux 标签丢失（踩坑 #201）。
// docker cp 把文件塞进 /system/etc/permissions 会在容器 Docker 可写层 copy-up 出 /system/etc、
// /system/etc/permissions 两个目录——copy-up 不带 security.selinux → 变 unlabeled。App（untrusted_app 等域）
// 没法 search 没标签的 /system/etc，开机读 /system/etc/llndk.libraries.txt 直接 EACCES → SIGABRT
// （输入法 / 拨号 / 搜索等 product 预装 App 开机就崩）。安卓又是强制模式（踩坑 #135），挡死。
// 这步在 start 之前、宿主机侧给可写层这几个节点补回 system_file（实测安卓认宿主机写的 security.selinux：
// 同一 inode，xattr 存的就是上下文字符串，由安卓自己的策略在访问时解释）。失败只记日志、不挡开机。
func (s *Service) labelInjectedSysEtc(ctx context.Context, container string) {
	up, err := s.run.Run(ctx, "docker", "inspect", "-f", "{{.GraphDriver.Data.UpperDir}}", container)
	if err != nil {
		log.Printf("容器 %s：取可写层目录失败，/system/etc 标签不补：%v", container, err)
		return
	}
	up = strings.TrimSpace(up)
	if up == "" {
		return
	}
	// 注入文件本身，以及被 copy-up 出来的两级父目录，都要补 system_file（和镜像里一致）。
	for _, rel := range []string{"system/etc", "system/etc/permissions", strings.TrimPrefix(sysLibInjected, "/")} {
		p := filepath.Join(up, rel)
		if _, e := os.Lstat(p); e != nil {
			continue // 没 copy-up 就不用补
		}
		// 值带末尾 0，和 cputree / phonecmd 里 lsetxattr 的写法一致。
		if e := syscall.Setxattr(p, "security.selinux", append([]byte("u:object_r:system_file:s0"), 0), 0); e != nil {
			log.Printf("容器 %s：给 %s 补 SELinux 标签失败：%v", container, rel, e)
		}
	}
}
