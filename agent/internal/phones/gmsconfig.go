package phones

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// 商店版（安卓 15/16 带谷歌服务）：开机挂一个静态资源覆盖包进 /vendor/overlay，把框架的「设备配置者」
// （config_deviceConfiguratorPackageName）设成谷歌服务，和真谷歌手机一样。
// 不设的话谷歌服务写系统功能开关（DeviceConfig）被拒，每次开机 ~2000 条 SecurityException（功能体检 2027-01-02，踩坑 #286）。
// vendor / odm / system 分区的覆盖包才能改框架里没声明 overlayable 的资源（product 分区不行）；覆盖包源码和编译在 host/gmsconfig。
// 放 /vendor/overlay（镜像里没有这个目录，docker 建挂载点时建出来，标签是 unlabeled，writeBindPaths 把它交给小助手重打）。
// 不能放 /odm/overlay：镜像里它是指向 /vendor/odm/overlay 的链接，system_server 开着覆盖包的文件去 fork 时，
// zygote 按真路径查「允许带过去的文件」名单，/vendor/odm/overlay 不在名单里 → 「Not allowlisted」直接中止，
// 开不了机、反复重启（2027-01-02 实测，踩坑 #286）。名单里有 /vendor/overlay、/odm/overlay、/product/overlay 等。
const gmsConfigOverlay = "/vendor/overlay/DeviceConfigOverlay.apk"
const gmsConfigLabelDir = "/vendor/overlay"

func (s *Service) gmsConfigBinds(p store.Phone) []string {
	if !managed(p) || s.cfg.Tools == nil {
		return nil
	}
	b, err := fs.ReadFile(s.cfg.Tools, "gmsconfig.apk")
	if err != nil || len(b) == 0 {
		return nil
	}
	dir := filepath.Join(s.phoneDir(p.ID), "overlay")
	_ = os.MkdirAll(dir, 0o755)
	f := filepath.Join(dir, filepath.Base(gmsConfigOverlay))
	if err := os.WriteFile(f, b, 0o644); err != nil {
		log.Printf("手机 %s：配置覆盖包没写出来：%v", p.ID, err)
		return nil
	}
	return []string{f + ":" + gmsConfigOverlay + ":ro"}
}
