package phones

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// 系统特性（pm list features）照真机（2026-11-24，学魔云腾：它的机型包录了真机的特性列表，云机照着报）。
// 以前所有手机报的都是镜像自带的 64 项：有真机没有的 android.hardware.ethernet，没有真机都有的蓝牙 LE、GPS、陀螺仪、
// 光线、距离、NFC、指纹……App 用 hasSystemFeature 一查就和机型对不上。
// 做法：开机前把镜像的 /vendor/etc/permissions/handheld_core_hardware.xml 换成「原文件 + 真机多出来的特性 +
// 真机没有的特性标成 unavailable-feature」（安卓读完每个特性文件都会把 unavailable 的删掉，所以写在哪个文件里都生效）。
// 换的是镜像里本来就有的文件名，不会让 /vendor/etc/permissions 变成没标签的目录。
// 不是全照搬，有几类按板子来（照搬会让 App 用上板子没有的能力，或者系统服务起不来）：
//   - 显卡（Vulkan / OpenGL 版本）、密钥库（keystore 版本、StrongBox）、内存档位：按板子真实能力
//   - 需要对应硬件服务、声称了却没有会让系统服务崩的（红外、WiFi Aware / RTT / 直连、UWB、Thread……）：不加
//   - 传感器：只报这台手机真有的（sensorshim.go：真机有的那几种里我们能喂数据的）
//   - 电话、WiFi、蓝牙、触屏、屏幕方向、定位、麦克风这些在用的：不删（电话的子特性是安卓 14 起框架要的，真机包是 13 的也不删）
//   - 软件特性（android.software.*）按镜像的系统版本来，只补几个纯标志（verified_boot、midi……）
//   - 厂商特性（com.vivo.*、com.mediatek.* ……）照搬；谷歌的（com.google.*、cn.google.*）按镜像（cn.google.services 会让谷歌服务按国内版跑）

var (
	featKeepBoard = []string{"android.hardware.vulkan.", "android.hardware.opengles.", "android.hardware.hardware_keystore",
		"android.hardware.keystore.", "android.hardware.strongbox_keystore", "android.hardware.identity_credential",
		"android.hardware.security.model.", "android.hardware.ram.", "android.hardware.device_unique_attestation"}
	featNeverAdd = []string{"android.hardware.consumerir", "android.hardware.wifi.aware", "android.hardware.wifi.rtt",
		"android.hardware.wifi.direct", "android.hardware.uwb", "android.hardware.thread_network", "android.hardware.type.",
		"android.hardware.ethernet", "android.hardware.context_hub", "android.hardware.sensor."}
	featNeverRemove = []string{"android.hardware.telephony", "android.hardware.wifi", "android.hardware.bluetooth",
		"android.hardware.touchscreen", "android.hardware.faketouch", "android.hardware.screen.", "android.hardware.location",
		"android.hardware.microphone", "android.hardware.audio.output", "android.hardware.sensor.", "android.hardware.usb.accessory"}
	featSafeSoftware = map[string]bool{"android.software.midi": true, "android.software.verified_boot": true,
		"android.software.file_based_encryption": true, "android.software.securely_removes_users": true,
		"android.software.opengles.deqp.level": true, "android.software.vulkan.deqp.level": true, "android.software.erofs": true,
		"android.software.connectionservice": true}
)

// deqpLevelFeatures dEQP 测试套版本特性：值是「年<<16 | 月日」，描述 GPU 驱动过了哪一代的 dEQP 测试。
var deqpLevelFeatures = map[string]bool{"android.software.opengles.deqp.level": true, "android.software.vulkan.deqp.level": true}

// maxDeqpLevel 这个安卓版本的框架 Level 枚举支持到的 dEQP 上限（年份 = 2009+版本，格式 年<<16 | 0x0301，
// 安卓14=132580097、15=132645633、16=132711169）。机型档录了更新的（安卓15/16 机型的 deqp.level），照搬到
// 老镜像上框架的 Level 枚举越界 → system_server 崩溃循环开不了机（踩坑 #167，PKB110 建在 A14 上）。板子 GPU
// 驱动一直是 g18p0，deqp.level 本就该跟镜像版本的框架走，把机型档的值钳到这个上限即可（不崩、也不虚报更新的能力）。
func maxDeqpLevel(androidVersion int) int {
	if androidVersion < 10 {
		return 0 // 认不出版本就不钳（老流程）
	}
	return (2009+androidVersion)<<16 | 0x0301
}

func hasPrefixAny(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// parseFeatureList 机型档案里的列表（「名字」或「名字=版本」）。
func parseFeatureList(list []string) map[string]int {
	out := map[string]int{}
	for _, f := range list {
		name, ver, _ := strings.Cut(strings.TrimSpace(f), "=")
		if name == "" {
			continue
		}
		v, _ := strconv.Atoi(ver)
		out[name] = v
	}
	return out
}

// planFeatures 比对镜像和真机的特性：要加的（名字 → 版本）、要标成没有的。
// maxDeqp：这个安卓版本的 dEQP level 上限，机型档录的 deqp.level 超过就钳到它（踩坑 #167，0 表示不钳）。
func planFeatures(img, real map[string]int, haveSensors map[string]bool, maxDeqp int) (add map[string]int, remove []string) {
	add = map[string]int{}
	for name, ver := range real {
		if _, ok := img[name]; ok {
			continue
		}
		switch {
		case strings.HasPrefix(name, "android.hardware."):
			if hasPrefixAny(name, featKeepBoard) || (hasPrefixAny(name, featNeverAdd) && !haveSensors[name]) {
				continue
			}
		case strings.HasPrefix(name, "android.software."):
			if !featSafeSoftware[name] {
				continue
			}
		case strings.HasPrefix(name, "android."), strings.HasPrefix(name, "com.google."), strings.HasPrefix(name, "cn.google."):
			continue
		}
		if deqpLevelFeatures[name] && maxDeqp > 0 && ver > maxDeqp {
			ver = maxDeqp // 机型比镜像新：钳到镜像版本的框架能认的 level，不然驱动越界崩（踩坑 #167）
		}
		add[name] = ver
	}
	for name := range img {
		if _, ok := real[name]; ok || !strings.HasPrefix(name, "android.hardware.") {
			continue
		}
		if hasPrefixAny(name, featKeepBoard) || hasPrefixAny(name, featNeverRemove) {
			continue
		}
		remove = append(remove, name)
	}
	sort.Strings(remove)
	return add, remove
}

// parseFeatureXML 一个特性文件里声明的特性（名字 → 版本）。
func parseFeatureXML(b []byte, into map[string]int) {
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		tok, err := d.Token()
		if err != nil {
			return
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "feature" {
			continue
		}
		var name string
		var ver int
		for _, a := range se.Attr {
			switch a.Name.Local {
			case "name":
				name = a.Value
			case "version":
				ver, _ = strconv.Atoi(a.Value)
			}
		}
		if name != "" {
			into[name] = ver
		}
	}
}

// featuresXML 原文件 + 要加的 + 标成没有的，插在最后的 </permissions> 前面。
func featuresXML(orig []byte, add map[string]int, remove []string) ([]byte, error) {
	i := bytes.LastIndex(orig, []byte("</permissions>"))
	if i < 0 {
		return nil, fmt.Errorf("特性文件里没有 </permissions>")
	}
	names := make([]string, 0, len(add))
	for n := range add {
		names = append(names, n)
	}
	sort.Strings(names)
	var b bytes.Buffer
	b.Write(orig[:i])
	for _, n := range names {
		if add[n] != 0 {
			fmt.Fprintf(&b, "    <feature name=\"%s\" version=\"%d\" />\n", xmlEscape(n), add[n])
		} else {
			fmt.Fprintf(&b, "    <feature name=\"%s\" />\n", xmlEscape(n))
		}
	}
	for _, n := range remove {
		fmt.Fprintf(&b, "    <unavailable-feature name=\"%s\" />\n", xmlEscape(n))
	}
	b.Write(orig[i:])
	return b.Bytes(), nil
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

const featureFile = "/vendor/etc/permissions/handheld_core_hardware.xml"

// imageFeatures 镜像 /vendor/etc/permissions 里声明的特性和 handheld_core_hardware.xml 原文（缓存在数据目录）。
func (s *Service) imageFeatures(ctx context.Context, image string) (map[string]int, []byte, error) {
	hwModulesMu.Lock()
	defer hwModulesMu.Unlock()
	dir, err := s.imageCacheDir(ctx, image)
	if err != nil {
		return nil, nil, err
	}
	perm := filepath.Join(dir, "vendor-permissions")
	if !fileExists(filepath.Join(perm, ".done")) {
		cid, err := s.run.Run(ctx, "docker", "create", image, "/system/bin/sh")
		if err != nil {
			return nil, nil, err
		}
		cid = strings.TrimSpace(cid)
		defer s.run.Run(ctx, "docker", "rm", cid) //nolint:errcheck
		_ = os.RemoveAll(perm)
		_ = os.MkdirAll(dir, 0o755)
		if out, err := s.run.Run(ctx, "docker", "cp", cid+":/vendor/etc/permissions", perm); err != nil {
			_ = os.RemoveAll(perm)
			return nil, nil, fmt.Errorf("取镜像特性文件：%v %s", err, out)
		}
		_ = os.WriteFile(filepath.Join(perm, ".done"), nil, 0o644)
	}
	orig, err := os.ReadFile(filepath.Join(perm, filepath.Base(featureFile)))
	if err != nil {
		return nil, nil, err
	}
	feats := map[string]int{}
	files, _ := filepath.Glob(filepath.Join(perm, "*.xml"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil {
			parseFeatureXML(b, feats)
		}
	}
	return feats, orig, nil
}

// featureBinds 机型录了真机特性列表时，开机前挂进去的特性文件。androidVersion 用来钳 deqp.level（踩坑 #167）。
// workingFeatures 这台手机上实际能用的硬件对应的系统特性（传感器、相机、定位、蓝牙 LE）。
// unlisted=true 表示机型没录真机特性清单：相机 / 定位 / 蓝牙这几项才按实际补；录了清单的照清单（planFeatures）。
func (s *Service) workingFeatures(ctx context.Context, image string, m *Model, unlisted, steps bool) map[string]bool {
	enabled := map[string]bool{}
	if s.cfg.Sensors && s.imageHasSensors(ctx, image) {
		enabled = sensorFeatures(sensorMask(m))
		if motionPlan(m).Hinge > 0 {
			enabled["android.hardware.sensor.hinge_angle"] = true
		}
		if steps {
			enabled["android.hardware.sensor.stepcounter"] = true
			enabled["android.hardware.sensor.stepdetector"] = true
		}
	}
	if s.imageLabel(ctx, image, "prism.camera") == "1" {
		// 模拟摄像头：后摄带闪光灯、能自动对焦，前摄一个（camera.go）
		enabled["android.hardware.camera.any"] = true
		if unlisted {
			for _, f := range []string{"camera", "camera.front", "camera.flash", "camera.autofocus"} {
				enabled["android.hardware."+f] = true
			}
		}
	}
	if unlisted {
		// 定位：管家总会挂上 gps / network / fused 三个定位源（location.go）
		enabled["android.hardware.location"] = true
		enabled["android.hardware.location.gps"] = true
		enabled["android.hardware.location.network"] = true
		if btAvailable() && s.cfg.Sensors && s.imageHasBT(ctx, image) {
			enabled["android.hardware.bluetooth"] = true
			enabled["android.hardware.bluetooth_le"] = true
		}
	}
	return enabled
}

func (s *Service) featureBinds(ctx context.Context, id, image string, m *Model, androidVersion int, gms bool, steps bool) []string {
	if m == nil {
		return nil
	}
	img, orig, err := s.imageFeatures(ctx, image)
	if err != nil {
		log.Printf("手机 %s：读镜像的系统特性失败，特性照镜像：%v", id, err)
		return nil
	}
	var add map[string]int
	var remove []string
	if len(m.Features) > 0 {
		add, remove = planFeatures(img, parseFeatureList(m.Features), sensorFeatures(sensorMask(m)), maxDeqpLevel(androidVersion))
	} else if _, ok := img["android.hardware.ethernet"]; ok {
		// 没录真机特性的（内置机型）：至少去掉「有线网口」，手机没有（检测器 #154）
		remove = []string{"android.hardware.ethernet"}
	}
	if gms && (androidVersion == 15 || androidVersion == 16) {
		storeOnlyFeatures(add)
		if add == nil {
			add = make(map[string]int)
		}
		if len(m.Features) > 0 {
			remove = planStoreNFC(androidVersion, gms, s.imageLabel(ctx, image, "prism.nfc") == "1", m.Features, img, add, remove)
		}
	}
	// 安卓 15/16（带不带商店都一样）：手机里实际能用的硬件，系统也要声明有，
	// App 用 hasSystemFeature 判断，声明少了就当没有（功能体检 2027-01-02：无商店版陀螺仪 / 闪光灯 / GPS / 蓝牙 LE 等对不上）。
	if androidVersion == 15 || androidVersion == 16 {
		if add == nil {
			add = make(map[string]int)
		}
		for name := range s.workingFeatures(ctx, image, m, len(m.Features) == 0, steps) {
			if _, exists := img[name]; !exists {
				add[name] = 0
			}
		}
	}
	// 没录真机特性、但资料标了「有 NFC」的机型：镜像带 NFC 驱动就声明上，带不带商店都一样（踩坑 #282）。
	// 复用商店版那套（安卓 16 的 NFC 服务启动要 HCE 声明，踩坑 #267）。
	if len(m.Features) == 0 && wantsNFC(m) && (androidVersion == 15 || androidVersion == 16) && s.imageLabel(ctx, image, "prism.nfc") == "1" {
		if add == nil {
			add = make(map[string]int)
		}
		remove = planStoreNFC(androidVersion, true, true, []string{q1NFC}, img, add, remove)
	}
	// A14 老 NFC 栈没硬件会 enableInternal 崩溃死循环（踩坑 #202，nfc.go 盖掉了 NfcNci App）：
	// 这里同步把 nfc 一家子特性标成没有，hasSystemFeature(NFC)=false，和「没 NFC 的真机」一致。
	if nfcDisabledVersion(androidVersion) {
		for _, f := range nfcFeatures {
			if !contains(remove, f) {
				remove = append(remove, f)
			}
		}
	}
	if len(add) == 0 && len(remove) == 0 {
		return nil
	}
	out, err := featuresXML(orig, add, remove)
	if err != nil {
		log.Printf("手机 %s：%v", id, err)
		return nil
	}
	dir := filepath.Join(s.phoneDir(id), "features")
	_ = os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, filepath.Base(featureFile))
	if err := os.WriteFile(p, out, 0o644); err != nil {
		return nil
	}
	return []string{p + ":" + featureFile + ":ro"}
}
