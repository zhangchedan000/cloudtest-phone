package phones

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 预装应用：把 APK 放进 DataDir/preinstall/（阿什本：/opt/prism-phone/data/preinstall/），
// 每台手机开机后自动装上（新建、一键重置、刷机之后的第一次开机都会装）。
//
// 目录里可以放两种东西：
//   - 直接放的 .apk 文件 = 单包应用（如 Aurora 商店），pm install 装；
//   - 子目录（里头放 base.apk + split_*.apk）= 分包应用（如 Chrome，谷歌现在都是分包），
//     整组用安装会话（install-create/write/commit）一起装——单个 pm install 装不了分包。
//
// 装过的记在手机里的 /data/local/pp-preinstalled（按名称记录分包集合和内容摘要）：
//   - 重置 / 刷机会清空 /data，记录跟着没了，所以会重新装；
//   - 用户自己在手机里卸载了，不会被装回来；
//   - 目录里换了新版本（内容或分包名称变化），下次开机会装新版本（覆盖升级）。
// 2026-11-15 用户要求：每台都预装 Chrome（纯净版安卓没有浏览器，手机里没法自己下载 APK）。
// 2026-11-30 Chrome 从 Play 下来是分包，加了分包安装支持（踩坑 #178 续⑥）。

const preinstallMarker = "/data/local/pp-preinstalled"

func (s *Service) preinstallDir() string { return filepath.Join(s.cfg.DataDir, "preinstall") }

// preinstallItem 一个要预装的东西：单个 apk，或一组分包（base + split_*）。
type preinstallItem struct {
	name         string // 记录名（文件名或子目录名）
	singleSHA    string
	legacy       string // v1 名称和大小
	key          string
	files        []string // apk 绝对路径；1 个 = 单包，多个 = 分包
	auroraUpdate bool
}

// preinstallItems 预装目录里要装的东西（按名字排序）。
func (s *Service) preinstallItems() ([]preinstallItem, error) {
	return s.preinstallItemsFor(false)
}

const (
	aurora484 = "fd9c75d90d0f4a7c132b9b4a5a2cf1992a45e03b8d8ff988b7dcfbc0db2c4d11"
	aurora486 = "83ead2873f1615e4ac87eafcba80dfb3f8c3969849f05faf1bcebeb9c1be2267"
)

// Only replace the known F-Droid build on managed Play images. Keep the
// shared directory, user APKs and missing (opted-out) packages untouched.
func (s *Service) preinstallItemsFor(storeEdition bool) ([]preinstallItem, error) {
	entries, err := os.ReadDir(s.preinstallDir())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var items []preinstallItem
	for _, e := range entries {
		if e.Type().IsRegular() && strings.EqualFold(filepath.Ext(e.Name()), ".apk") {
			info, err := e.Info()
			if err != nil {
				continue
			}
			items = append(items, preinstallItem{
				name:   e.Name(),
				legacy: fmt.Sprintf("%s %d", e.Name(), info.Size()),
				files:  []string{filepath.Join(s.preinstallDir(), e.Name())},
			})
			continue
		}
		if e.IsDir() {
			apks, size, err := apksInDir(filepath.Join(s.preinstallDir(), e.Name()))
			if err != nil || len(apks) == 0 {
				continue
			}
			items = append(items, preinstallItem{
				name:   e.Name(),
				legacy: fmt.Sprintf("%s %d", e.Name(), size),
				files:  apks,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })
	for i := range items {
		it := &items[i]
		h := sha256.New()
		for j, path := range it.files {
			digest, err := payloadHash(path)
			if err != nil {
				return nil, err
			}
			if storeEdition && it.name == auroraName && len(it.files) == 1 && digest == aurora484 {
				dir := filepath.Join(s.cfg.DataDir, "preinstall-store")
				upgrade := filepath.Join(dir, auroraName)
				di, dirErr := os.Lstat(dir)
				if info, statErr := os.Lstat(upgrade); dirErr == nil && di.IsDir() && statErr == nil && info.Mode().IsRegular() {
					if sum, hashErr := payloadHash(upgrade); hashErr == nil && sum == aurora486 {
						path, it.files[j], digest = upgrade, upgrade, sum
						it.auroraUpdate = true
					}
				}
			}
			if len(it.files) == 1 {
				it.singleSHA = digest
			}
			fmt.Fprintf(h, "%q:%s\n", filepath.Base(path), digest)
		}
		it.key = fmt.Sprintf("v2:%x %x", it.name, h.Sum(nil))
	}
	return items, nil
}

// apksInDir 列出目录里的 apk（base.apk 排最前，其余按名字），并返回总字节数。
func apksInDir(dir string) (files []string, size int64, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	var names []string
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.EqualFold(filepath.Ext(e.Name()), ".apk") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		names = append(names, e.Name())
		size += info.Size()
	}
	sort.Slice(names, func(i, j int) bool {
		if bi, bj := names[i] == "base.apk", names[j] == "base.apk"; bi != bj {
			return bi // base.apk 最前
		}
		return names[i] < names[j]
	})
	for _, n := range names {
		files = append(files, filepath.Join(dir, n))
	}
	return files, size, nil
}

// preinstall 在已开机的手机上装还没装过的预装应用。返回装上的名字和问题（问题不影响开机）。
func (s *Service) preinstall(ctx context.Context, id string) (installed, problems []string) {
	return s.installDefaults(ctx, id, false, nil)
}

// Only the exact legacy artifacts are affected. A user file with the same name is independent.
func optionalInstall(it preinstallItem) string {
	switch {
	case it.name == "pp-msa.apk" && it.singleSHA == "7bd66a01d6ee0ec22f3a76cf33ef7cd0f737493676770a2070b9b8a5b9a74440":
		return "pp-msa.apk 为旧版可选组件，需要时请手动安装并处理系统确认"
	case it.name == "pp-ime.apk" && it.singleSHA == "5a3c0be3d3ceab576dade9802f0d45068dac087f6d6e5978f0dbef7d5230b65c":
		return "旧版 pp-ime.apk 已停止自动安装，保留原件"
	}
	return ""
}

// Keep the shared v2 key readable by older agents. The Play overlay must
// never become the last digest for the shared 4.8.4 package.
func auroraV2(digest string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%q:%s\n", auroraName, digest)))
	return fmt.Sprintf("v2:%x %x", auroraName, sum)
}

func (s *Service) installDefaults(ctx context.Context, id string, storeEdition bool, notes *[]string) (installed, problems []string) {
	items, err := s.preinstallItemsFor(storeEdition)
	if err != nil {
		return nil, []string{"读预装目录失败：" + err.Error()}
	}
	if len(items) == 0 {
		return nil, nil
	}
	name := containerName(id)
	done, err := s.run.Run(ctx, "docker", "exec", name, "cat", preinstallMarker)
	if err != nil {
		// A transient exec/read error is not evidence of a fresh phone.
		if storeEdition && strings.TrimSpace(done) != "cat: "+preinstallMarker+": No such file or directory" {
			return nil, []string{"无法读取预装记录，已跳过预装，下次开机重试"}
		}
		done = ""
	}
	last := map[string]string{}
	for _, line := range strings.Split(done, "\n") {
		if i := strings.LastIndexByte(line, ' '); i > 0 {
			last[line[:i]] = line
		}
	}
	mark := func(it preinstallItem) {
		if _, err := s.run.Run(ctx, "docker", "exec", name, "sh", "-c", "echo "+shellQuote(it.key)+" >> "+preinstallMarker); err != nil {
			problems = append(problems, "写预装记录失败 "+it.name)
		}
	}
	var restoreVerifier func()
	for _, it := range items {
		prev := last[strings.Fields(it.key)[0]]
		if storeEdition && it.name == auroraName && (it.auroraUpdate || it.singleSHA == aurora484) {
			shared, overlay := auroraV2(aurora484), auroraV2(aurora486)
			play := "play:" + overlay
			applied := last[strings.Fields(play)[0]] == play
			// One append for both records. Also migrate earlier candidates that
			// wrote the 4.8.6 digest into the shared namespace.
			it.key = shared + "\n" + play
			if prev == overlay || (applied && prev != shared) {
				mark(it)
				applied = true
			}
			if it.auroraUpdate && applied {
				continue
			}
		}
		if storeEdition && it.name == auroraName && it.singleSHA == aurora484 {
			// Never install the shared version as a fallback.
			if notes != nil {
				*notes = append(*notes, "Aurora 4.8.6 专用包缺失或校验失败，已跳过旧版，下次开机重试")
			}
			continue
		}
		if prev == it.key {
			continue
		}
		// Existing phones may have removed or independently upgraded Aurora.
		// Never downgrade, reinstall a removed app or change signing channels.
		if it.auroraUpdate {
			installedSHA, probeErr := s.run.Run(ctx, "docker", "exec", name, "sh", "-c", auroraInstalledSHA)
			if probeErr != nil || strings.TrimSpace(installedSHA) == "" {
				problems = append(problems, "无法核对 Aurora Store 安装状态，下次开机重试")
				continue
			}
			current := strings.TrimSpace(installedSHA)
			fresh := current == "absent" && prev == "" && last[it.name] == ""
			if current != aurora484 && !fresh {
				mark(it)
				continue
			}
		} else if prev == "" && last[it.name] == it.legacy {
			// 首次迁移无法判断用户是否主动卸载。只登记基线，不强制补装。
			mark(it)
			continue
		}
		if storeEdition {
			if reason := optionalInstall(it); reason != "" {
				// 只提示一次：记进预装记录（和装过一样），下次开机就不再提示（12-21 复查第 8 条）。
				// 记录跟着 /data 走，重置后会再提示一次；用户以后手动装也不受影响。
				if notes != nil {
					*notes = append(*notes, reason)
				}
				mark(it)
				continue
			}
		}
		if restoreVerifier == nil {
			// 只在真要装的时候关，装完（函数返回时）改回原样，用户自己的设置不受影响（踩坑 #212）。
			restoreVerifier = s.adbVerifierOff(ctx, name)
			defer restoreVerifier()
		}
		var perr error
		ictx, cancel := context.WithTimeout(ctx, preinstallTimeout)
		if len(it.files) == 1 {
			perr = s.preinstallOne(ictx, name, it.files[0])
		} else {
			perr = s.preinstallSplit(ictx, name, it.files)
		}
		cancel()
		if perr != nil {
			problems = append(problems, fmt.Sprintf("预装 %s 失败：%v", it.name, perr))
			continue
		}
		mark(it)
		installed = append(installed, it.name)
	}
	if !storeEdition && len(installed) > 0 && strings.TrimSpace(done) == "" {
		s.relayoutLauncher(ctx, name)
	}
	return installed, problems
}

const auroraInstalledSHA = `p=$(pm path com.aurora.store)
case "$p" in
  "") pm list packages com.aurora.store | grep -qx 'package:com.aurora.store' && exit 1
      pm path android | grep -q '^package:' && echo absent ;;
  package:*) file=$(echo "$p" | head -n 1); sha256sum "${file#package:}" | cut -d' ' -f1 ;;
  *) exit 1 ;;
esac`

// preinstallTimeout 一个预装应用最多装多久（Chrome 分包 240MB 也就几十秒）。超时算这一个装失败，不把开机后设置整个卡住。
var preinstallTimeout = 3 * time.Minute

// adbVerifierOff 装应用前暂时关掉「通过 ADB 安装时验证应用」，返回改回原样的函数。
// 谷歌版手机的 Play 保护会把旧 targetSdk 的 App（如我们的 OAID 组件，targetSdk 25）当「为旧版安卓构建的不安全应用」
// 拦下并弹窗等人点，pm install 就一直不返回：开机预装时开机后设置卡在「进行中」（踩坑 #212），
// 网页 / AI 装 App 时等满超时才失败（2026-12-11 实测）。只在安装期间关，装完改回原值（原来没设过就删掉）；
// 没有谷歌服务的手机这个设置本来就不起作用，改了也无害。5fd45e5 去掉过，2026-12-21 用户要求补回。
func (s *Service) adbVerifierOff(ctx context.Context, name string) func() {
	const key = "verifier_verify_adb_installs"
	orig, err := s.run.Run(ctx, "docker", "exec", name, "settings", "get", "global", key)
	if err != nil {
		return func() {}
	}
	orig = strings.TrimSpace(orig)
	_, _ = s.run.Run(ctx, "docker", "exec", name, "settings", "put", "global", key, "0")
	return func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if orig == "" || orig == "null" {
			_, _ = s.run.Run(rctx, "docker", "exec", name, "settings", "delete", "global", key)
		} else {
			_, _ = s.run.Run(rctx, "docker", "exec", name, "settings", "put", "global", key, orig)
		}
	}
}

// preinstallOne 装单个 apk。
func (s *Service) preinstallOne(ctx context.Context, name, local string) error {
	const remote = "/data/local/tmp/pp-preinstall.apk"
	if out, err := s.run.Run(ctx, "docker", "cp", local, name+":"+remote); err != nil {
		return fmt.Errorf("传进手机失败：%v %s", err, strings.TrimSpace(out))
	}
	// 新手机刚开机时 /data 还在重打 SELinux 标签，docker cp 进来的文件标签可能让安装器打不开
	// （踩坑 #183：报 "Unable to open file"）。装之前 restorecon 一下，强制成 shell_data_file（没 SELinux 的机器忽略）。
	_, _ = s.run.Run(ctx, "docker", "exec", name, "restorecon", remote)
	out, err := s.run.Run(ctx, "docker", "exec", name, "pm", "install", "-r", remote)
	_, _ = s.run.Run(ctx, "docker", "exec", name, "rm", "-f", remote)
	if err != nil || !strings.Contains(out, "Success") {
		return fmt.Errorf("%s", strings.TrimSpace(out+" "+errText(err)))
	}
	return nil
}

// preinstallSplit 装一组分包（base + split_*）：install-create → 每个 install-write → install-commit。
// 分包名从文件名推：base.apk→base；split_<名>.apk→<名>。单个 pm install 装不了分包，必须走安装会话。
func (s *Service) preinstallSplit(ctx context.Context, name string, locals []string) error {
	var remotes []string
	defer func() {
		for _, r := range remotes {
			_, _ = s.run.Run(ctx, "docker", "exec", name, "rm", "-f", r)
		}
	}()
	out, err := s.run.Run(ctx, "docker", "exec", name, "cmd", "package", "install-create", "-r", "-d")
	if err != nil {
		return fmt.Errorf("建安装会话失败：%v %s", err, strings.TrimSpace(out))
	}
	sess := sessionID(out)
	if sess == "" {
		return fmt.Errorf("拿不到安装会话号：%s", strings.TrimSpace(out))
	}
	for i, local := range locals {
		remote := fmt.Sprintf("/data/local/tmp/pp-split-%d.apk", i)
		if o, e := s.run.Run(ctx, "docker", "cp", local, name+":"+remote); e != nil {
			return fmt.Errorf("传 %s 失败：%v %s", filepath.Base(local), e, strings.TrimSpace(o))
		}
		remotes = append(remotes, remote)
		_, _ = s.run.Run(ctx, "docker", "exec", name, "restorecon", remote) // 同 preinstallOne，防早开机标签不对装不上（踩坑 #183）
		sp := splitName(filepath.Base(local))
		o, e := s.run.Run(ctx, "docker", "exec", name, "cmd", "package", "install-write", sess, sp, remote)
		if e != nil || !strings.Contains(o, "Success") {
			return fmt.Errorf("写分包 %s 失败：%s", sp, strings.TrimSpace(o+" "+errText(e)))
		}
	}
	out, err = s.run.Run(ctx, "docker", "exec", name, "cmd", "package", "install-commit", sess)
	if err != nil || !strings.Contains(out, "Success") {
		return fmt.Errorf("提交安装失败：%s", strings.TrimSpace(out+" "+errText(err)))
	}
	return nil
}

// sessRe 从 "Success: created install session [123456]" 里取会话号。
var sessRe = regexp.MustCompile(`\[(\d+)\]`)

func sessionID(out string) string {
	if m := sessRe.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// splitName base.apk→base；split_<名>.apk→<名>；其它按去扩展名的文件名。
func splitName(file string) string {
	base := strings.TrimSuffix(file, filepath.Ext(file))
	if strings.HasPrefix(base, "split_") {
		return base[len("split_"):]
	}
	return base
}

// relayoutLauncher 让安卓自带桌面重新按默认布局摆一次图标。
// 原因（2026-11-15 实测）：命令行装的 App 不会自动放到桌面上，只在应用列表里（加 --install-reason 也没用）；
// 而默认布局底栏留了一格给浏览器，第一次开机时还没有浏览器所以空着。装完 Chrome 后清一下桌面的数据，
// 它重新布局，Chrome 就自动填进那一格。只在全新的手机（第一次预装）上做，不会弄乱用户自己整理过的桌面。
func (s *Service) relayoutLauncher(ctx context.Context, name string) {
	out, _ := s.run.Run(ctx, "docker", "exec", name, "cmd", "package", "resolve-activity", "--brief",
		"-c", "android.intent.category.HOME", "-a", "android.intent.action.MAIN")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	home := strings.TrimSpace(lines[len(lines)-1])
	const aosp = "com.android.launcher3/"
	if !strings.HasPrefix(home, aosp) {
		return // 不是安卓自带桌面，不动
	}
	if _, err := s.run.Run(ctx, "docker", "exec", name, "pm", "clear", "com.android.launcher3"); err != nil {
		return
	}
	// 实测（踩坑 #32）：清完数据系统马上重开桌面，正好撞上旧窗口还在退出，桌面没起来、之后按主页键也不再启动
	// （系统以为它还开着）→ 一直黑屏。所以先彻底停掉，再打开桌面，确认进程起来了；没起来就再来一次。
	_, _ = s.run.Run(ctx, "docker", "exec", name, "am", "force-stop", "com.android.launcher3")
	for try := 0; try < 5; try++ {
		_, _ = s.run.Run(ctx, "docker", "exec", name, "am", "start", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.HOME")
		for wait := 0; wait < 5; wait++ {
			time.Sleep(s.pollEvery())
			if pid, err := s.run.Run(ctx, "docker", "exec", name, "pidof", "com.android.launcher3"); err == nil && strings.TrimSpace(pid) != "" {
				return
			}
		}
		_, _ = s.run.Run(ctx, "docker", "exec", name, "am", "force-stop", "com.android.launcher3")
	}
}
