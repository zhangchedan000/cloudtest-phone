package phones

import (
	"context"
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Only the mounted, empty data volume is proof of a new workspace. A missing
// install marker or an agent restart must never reset a user's launcher.
func blankStoreData(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() != "lost+found" || !e.IsDir() {
			return false
		}
	}
	return true
}

//go:embed launcher_slot.py
var launcherSlot string

const storeHomeProbe = `
home=$(cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tail -1)
case "$home" in com.android.launcher3/*) ;; *) echo other; exit 0;; esac
cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER com.android.chrome | tail -1
`

// One refresh after the last installation, only if the new layout changed.
// Never clear, force-stop or retry a launcher restart. Normal readiness checks
// wait for HOME and Google services after this step.
const refreshStoreHome = `
home=$(cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tail -1)
case "$home" in com.android.launcher3/*) ;; *) exit 0;; esac
restorecon /data/data/com.android.launcher3/shared_prefs/com.android.launcher3.prefs.xml 2>/dev/null || true
old=$(pidof com.android.launcher3)
case "$old" in *[!0-9]*|""|0|1) exit 0;; esac
kill -TERM "$old" || exit 1
am start -a android.intent.action.MAIN -c android.intent.category.HOME >/dev/null
`

func (s *Service) storeHomePending(id string) bool {
	marker := filepath.Join(s.dataDir(id), "data/com.android.launcher3/files/.pp-home-v21")
	for _, file := range []string{marker, marker + ".waiting"} {
		if info, err := os.Lstat(file); err == nil && info.Mode().IsRegular() && info.Size() <= 256 {
			return true
		}
	}
	return false
}

func (s *Service) initStoreHome(parent context.Context, id string, fresh bool) string {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	name := containerName(id)
	for attempt := 0; ; attempt++ {
		raw, err := s.run.Run(ctx, "docker", "exec", name, "sh", "-c", storeHomeProbe)
		if err != nil {
			return "未能核实默认桌面，已保留原布局"
		}
		comp := strings.TrimSpace(raw)
		if comp == "other" {
			return ""
		}
		if !strings.HasPrefix(comp, "com.android.chrome/") {
			comp = ""
		}
		out, err := exec.CommandContext(ctx, "python3", "-I", "-B", "-c", launcherSlot, s.dataDir(id), comp, strconv.FormatBool(fresh)).Output()
		if err != nil {
			return "首次桌面布局无法确认，未重置桌面"
		}
		result := strings.TrimSpace(string(out))
		switch result {
		case "changed":
			// 刷新（含给新写的桌面配置补 SELinux 标签）单独计时：前面探测 + 写布局可能已用掉大半个 15 秒，
			// 板子忙时共用超时会把 restorecon 掐掉，配置文件就一直没标签，桌面读不了（12-21 复查第 3 条）。
			rctx, rcancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
			_, err = s.run.Run(rctx, "docker", "exec", name, "sh", "-c", refreshStoreHome)
			rcancel()
			if err != nil {
				return "桌面布局已保存，等待系统刷新"
			}
			return ""
		case "skip":
			return ""
		case "busy", "missing":
			if attempt < 2 && waitGMS(ctx, time.Second) {
				continue
			}
			if result == "missing" {
				return "Chrome 尚未就绪，保留布局，下次开机核对后补装图标"
			}
			return "桌面文件尚未就绪或有写入冲突，已跳过刷新"
		case "conflict":
			return "检测到桌面布局或偏好已变更，保留用户设置"
		default:
			return "桌面布局不兼容或无空位，已保留当前布局"
		}
	}
}
