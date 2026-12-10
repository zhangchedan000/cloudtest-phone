package phones

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// 生活痕迹（2026-12-01，对齐魔云腾 baseCfg.json，踩坑 #187）：新开的手机通讯录/通话记录/短信都是空的——
// 风控/社交 App 一读这些空空如也，是「刚造出来的虚拟机」的破绽。开机后按这台的种子生成一批固定的假数据灌进去。
//
// 注入走 adb shell（shell 域）：管家在手机里跑命令的小助手(cmdd)是内核域(u:r:kernel:s0)，content provider 碰不了
// （#185 同源）；手机的 adbd 把 shell 跑在 u:r:shell:s0，content 在这个域里能正常插（通讯录还能正确聚合）。
// 把板子自己的 adb 公钥授权进这台手机（cmdd 能写 /data/misc/adb/adb_keys），临时单独拉起 adbd（不动 app 可见的
// Settings.Global.adb_enabled，踩坑 #245）adb connect 后灌，完事停掉。
// 短信 provider 只许默认短信 App 写，content 插不进 → 用管家现成的 modem 注入几条（走正规收信路）。marker 防重复。

const lifeMarker = "/data/local/tmp/.pp_life_seeded"
const lifeSMSMarker = "/data/local/tmp/.pp_life_sms" // 短信删不掉（镜像只许默认短信 App 删），单独记「已发过」防重试重发

// seedLifeTraces 开机后一次性灌通讯录 + 通话记录 + 几条短信。失败不影响别的（尽力而为）。
func (s *Service) seedLifeTraces(ctx context.Context, id string, p store.Phone) {
	if s.cfg.SELinux == "" || s.cfg.InitHelper == "" || p.IP == "" {
		return // 老镜像/没开 SELinux 不折腾；没 IP 连不上 adb
	}
	// 整个灌数据限时，adb 卡住也绝不拖累开机流程。content insert 每条经 adb 约 1~2 秒（app_process 启动），
	// 几十条要分把钟，给足预算（后台 goroutine，不挡别的）。
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	name := containerName(id)
	has := func(marker string) bool {
		out, _ := s.run.Run(ctx, "docker", "exec", name, "sh", "-c", "[ -f "+marker+" ] && echo y")
		return strings.TrimSpace(out) == "y"
	}
	contactsDone, smsDone := has(lifeMarker), has(lifeSMSMarker)
	if contactsDone && smsDone {
		return
	}
	// 一、通讯录 + 通话（走 adb，marker 没置位才做；灌入本身幂等，重试不会重复）
	if !contactsDone {
		s.seedContactsCalls(ctx, id, p, name)
	}
	// 二、短信（走 modem，不需要 adb；自己的子 marker 防重发，telephony 没就绪就等下次开机补）
	if !smsDone {
		s.seedHistorySMS(ctx, id)
	}
}

// seedContactsCalls 走 adb 把通讯录 + 通话记录灌进去，成功后置 lifeMarker。
func (s *Service) seedContactsCalls(ctx context.Context, id string, p store.Phone, name string) {
	pub, err := boardADBPub(ctx, s)
	if err != nil || pub == "" {
		return
	}
	// 1) 授权板子 adb 公钥进这台手机（照 adbkey.go）
	authScript := `f=/data/misc/adb/adb_keys; mkdir -p /data/misc/adb && touch $f && (grep -qxF "$1" $f || echo "$1" >> $f) && chown system:shell $f && chmod 640 $f`
	if _, err := s.run.Run(ctx, "docker", "exec", name, "sh", "-c", authScript, "adbkey", pub); err != nil {
		return
	}
	// 2) 临时单独拉起 adbd 注入——绝不碰 app 可见的 Settings.Global.adb_enabled（探针会读它，置 1 就是「这是
	//    台能被 adb 调试的机器」的破绽，踩坑 #245）。SELinux 下普通 App 读不到 /proc/net/tcp，adbd 监听 :5555
	//    本身不暴露给 App；只要 adb_enabled 恒为 0 探针就干净。ctl.start 起来的 adbd 照样跑在 u:r:shell:s0，
	//    content 能正常插（实测框架 AdbService 不会因为 adb_enabled=0 把它停掉）。用户自己开着 USB 调试就按原样走。
	wasOn := p.Adb
	if !wasOn {
		_, _ = s.run.Run(ctx, "docker", "exec", name, "setprop", "service.adb.tcp.port", "5555")
		_, _ = s.run.Run(ctx, "docker", "exec", name, "setprop", "ctl.start", "adbd")
	}
	defer func() {
		// 灌完停掉临时拉起的 adbd（这几分钟里用户可能在管理页把 USB 调试打开了，开了就别停）
		if !wasOn && !s.adbOnNow(id) {
			_, _ = s.run.Run(context.Background(), "docker", "exec", name, "setprop", "ctl.stop", "adbd")
			_, _ = s.run.Run(context.Background(), "docker", "exec", name, "setprop", "service.adb.tcp.port", "")
		}
	}()
	// 3) 等 adbd 起来、授权生效，连上（开机刚完成时 adbd 可能还没起、key 还没加载，要重试）
	target := p.IP + ":5555"
	defer func() { _, _ = s.run.Run(context.Background(), "adb", "disconnect", target) }()
	// 4) 灌通讯录 + 通话（幂等：脚本开头先按本机号码删旧的再插）。中途 adb 断了（有人开关 USB 调试会让
	// adbd 重启，adb shell 返回 255）就重连再灌一遍，最多 3 次（踩坑 #214）。
	script := lifeInjectScript(lifeSeed(id, p))
	for try := 1; ; try++ {
		if !s.lifeADBReady(ctx, target) {
			log.Printf("手机 %s：生活痕迹——adb 一直连不上/没授权，跳过", id)
			return
		}
		out, err := s.run.Run(ctx, "adb", "-s", target, "shell", script)
		if err == nil && strings.Contains(out, "pp_life_ok") {
			break
		}
		if try >= 3 || ctx.Err() != nil {
			log.Printf("手机 %s：生活痕迹——灌数据失败：%v %s", id, err, out)
			return
		}
		time.Sleep(lifeRetryWait)
	}
	_, _ = s.run.Run(ctx, "docker", "exec", name, "sh", "-c", "touch "+lifeMarker)
}

var lifeRetryWait = 3 * time.Second

// lifeADBReady 断开重连，直到 adb shell 能跑命令（最多试 10 次）。
func (s *Service) lifeADBReady(ctx context.Context, target string) bool {
	for i := 0; i < 10 && ctx.Err() == nil; i++ {
		_, _ = s.run.Run(ctx, "adb", "disconnect", target)
		_, _ = s.run.Run(ctx, "adb", "connect", target)
		if out, err := s.run.Run(ctx, "adb", "-s", target, "shell", "echo pp_ready"); err == nil && strings.Contains(out, "pp_ready") {
			return true
		}
		time.Sleep(lifeRetryWait)
	}
	return false
}

// adbOnNow 用户现在给这台设的 USB 调试开关（读不到按关）。
func (s *Service) adbOnNow(id string) bool {
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	return err == nil && p.Adb
}

// waitTelephonyReady 等 telephony 注册好（SIM 加载 + 入网），modem 的 +CMT 才会被框架收下写进短信库。
// 开机 boot_completed 时 RIL 往往还没注册完，这时发短信会被静默丢弃（踩坑 #188）。getprop 走内核域能读。
func (s *Service) waitTelephonyReady(ctx context.Context, name string) bool {
	for i := 0; i < 20 && ctx.Err() == nil; i++ {
		out, _ := s.run.Run(ctx, "docker", "exec", name, "sh", "-c",
			`echo "$(getprop gsm.sim.state)|$(getprop gsm.operator.numeric)"`)
		out = strings.TrimSpace(out)
		f := strings.SplitN(out, "|", 2)
		if len(f) == 2 {
			st := strings.ToUpper(f[0])
			if (strings.Contains(st, "READY") || strings.Contains(st, "LOADED")) && strings.TrimSpace(f[1]) != "" {
				return true
			}
		}
		time.Sleep(3 * time.Second)
	}
	return false
}

// seedHistorySMS 用 modem 注入几条「最近收到的」短信（验证码 / 运营商通知），走正规收信路。
// 短信 provider 只许默认短信 App 用 content 写，所以借管家现成的 SendSMS（+CMT 上报）。
func (s *Service) seedHistorySMS(ctx context.Context, id string) {
	name := containerName(id)
	// 短信删不掉，靠子 marker 防重试重发（踩坑 #189）：发过就别再发。
	if out, _ := s.run.Run(ctx, "docker", "exec", name, "sh", "-c", "[ -f "+lifeSMSMarker+" ] && echo y"); strings.TrimSpace(out) == "y" {
		return
	}
	// 先等 telephony 就绪，否则 +CMT 被丢（踩坑 #188）。等不到就不发（宁可没短信，也别发了不落库看着像成功）。
	// telephony 就绪就是能收短信的真正前提；发信走 sendSMS(..., false) 不卡「开机中」，不用再等管家翻 running（踩坑 #190）。
	if !s.waitTelephonyReady(ctx, name) {
		log.Printf("手机 %s：生活痕迹——telephony 没就绪，跳过短信", id)
		return
	}
	var sd int64
	for _, c := range id {
		sd = sd*131 + int64(c)
	}
	r := rand.New(rand.NewSource(sd ^ 0x5a5a))
	code := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte('0' + r.Intn(10))
		}
		return string(b)
	}
	msgs := []struct{ from, body string }{
		{"10086", "【中国移动】尊敬的用户，您本月已使用数据流量" + fmt.Sprintf("%d", 3+r.Intn(20)) + ".5GB，剩余" + fmt.Sprintf("%d", 1+r.Intn(10)) + "GB，详情请登录中国移动APP查询。"},
		{"95588", "【工商银行】您尾号" + code(4) + "的账户" + fmt.Sprintf("%02d", 1+r.Intn(28)) + "日支出人民币" + fmt.Sprintf("%d.00", 10+r.Intn(500)) + "元，余额" + fmt.Sprintf("%d.%02d", 100+r.Intn(9000), r.Intn(100)) + "元。"},
		{"1069" + code(6), "【淘宝】您的验证码是" + code(6) + "，10分钟内有效，请勿泄露给他人。"},
		{"12306", "【铁路12306】您的验证码" + code(6) + "，用于登录验证，10分钟内有效，请勿泄露。"},
	}
	k := 2 + r.Intn(2) // 发 2~3 条
	ok := true
	for i := 0; i < k && i < len(msgs); i++ {
		var err error
		for try := 0; try < 6 && ctx.Err() == nil; try++ { // modem 偶尔还没准备好，重试几次
			if err = s.sendSMS(ctx, id, msgs[i].from, msgs[i].body, false); err == nil {
				break
			}
			time.Sleep(3 * time.Second)
		}
		if err != nil {
			ok = false
			log.Printf("手机 %s：生活痕迹——发短信失败：%v", id, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if ok {
		_, _ = s.run.Run(ctx, "docker", "exec", name, "sh", "-c", "touch "+lifeSMSMarker)
	}
}

// boardADBPub 板子上管家自己的 adb 公钥（没有就生成一份）。
func boardADBPub(ctx context.Context, s *Service) (string, error) {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "/root"
	}
	key := filepath.Join(home, ".android", "adbkey")
	pubPath := key + ".pub"
	if b, err := os.ReadFile(pubPath); err == nil && len(b) > 100 {
		return strings.TrimSpace(string(b)), nil
	}
	_ = os.MkdirAll(filepath.Dir(key), 0o700)
	if _, err := s.run.Run(ctx, "adb", "keygen", key); err != nil {
		return "", err
	}
	b, err := os.ReadFile(pubPath)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// lifeContact 一个假联系人。
type lifeContact struct {
	name string
	num  string
}

// lifeSeed 按这台手机生成一批固定的生活痕迹（通讯录 + 通话记录）。
func lifeSeed(id string, p store.Phone) ([]lifeContact, []string) {
	var sd int64
	for _, c := range id {
		sd = sd*131 + int64(c)
	}
	r := rand.New(rand.NewSource(sd))
	n := 12 + r.Intn(7) // 12~18 个联系人（每个要 4 次 content 调用、约 6 秒，别太多拖太久）
	contacts := make([]lifeContact, 0, n)
	used := map[string]bool{}
	for i := 0; i < n; i++ {
		num := cnMobile(r)
		if used[num] {
			continue
		}
		used[num] = true
		contacts = append(contacts, lifeContact{name: cnName(r), num: num})
	}
	// 通话记录：8~15 条，近 45 天内，六成是通讯录里的号、四成陌生号
	m := 8 + r.Intn(8)
	calls := make([]string, 0, m)
	now := p.CreatedAt
	if now.IsZero() {
		now = time.Now()
	}
	for i := 0; i < m; i++ {
		var num string
		if len(contacts) > 0 && r.Intn(10) < 6 {
			num = contacts[r.Intn(len(contacts))].num
		} else {
			num = cnMobile(r)
		}
		typ := 1 + r.Intn(3) // 1 来电 2 去电 3 未接
		dur := 0             // 未接时长 0
		if typ != 3 {
			dur = 5 + r.Intn(600)
		}
		ms := now.Add(-time.Duration(r.Intn(45*24*60)) * time.Minute).UnixMilli()
		calls = append(calls, fmt.Sprintf("%s|%d|%d|%d", num, ms, dur, typ))
	}
	return contacts, calls
}

// lifeInjectScript 生成一段 adb shell 脚本：把通讯录、通话记录用 content insert 灌进去。
// 幂等（踩坑 #189）：开头先按本机确定性号码删掉已有的联系人/通话——seed 跑一半被 kill（marker 没置位）、
// 下次重试会用同一批确定性号码再插一遍，不先删就重复（实测 46 条、号码两两重复）。全新机器无匹配=空操作。
func lifeInjectScript(contacts []lifeContact, calls []string) string {
	var b strings.Builder
	b.WriteString("set +e\n")
	// 先清掉本机这批号码的旧痕迹（联系人按号码查 raw_contact_id 删整条；通话按号码删）
	nums := map[string]bool{}
	for _, c := range contacts {
		nums[c.num] = true
	}
	for _, c := range calls {
		if f := strings.Split(c, "|"); len(f) == 4 {
			nums[f[0]] = true
		}
	}
	for num := range nums {
		b.WriteString(`for r in $(content query --uri content://com.android.contacts/data/phones --where "data1='` + num + `'" --projection raw_contact_id 2>/dev/null | grep -oE "raw_contact_id=[0-9]+" | grep -oE "[0-9]+"); do content delete --uri content://com.android.contacts/raw_contacts --where "_id=$r" >/dev/null 2>&1; done` + "\n")
		b.WriteString(`content delete --uri content://call_log/calls --where "number='` + num + `'" >/dev/null 2>&1` + "\n")
	}
	for _, c := range contacts {
		// 建 raw_contact → 取刚建的 _id → 插姓名、电话
		b.WriteString(`rid=$(content insert --uri content://com.android.contacts/raw_contacts --bind account_name:n: --bind account_type:n: >/dev/null 2>&1; content query --uri content://com.android.contacts/raw_contacts --projection _id --sort "_id DESC" 2>/dev/null | head -1 | grep -oE "_id=[0-9]+" | grep -oE "[0-9]+")` + "\n")
		b.WriteString(`[ -n "$rid" ] && content insert --uri content://com.android.contacts/data --bind raw_contact_id:i:$rid --bind mimetype:s:vnd.android.cursor.item/name --bind data1:s:` + shq(c.name) + ` >/dev/null 2>&1` + "\n")
		b.WriteString(`[ -n "$rid" ] && content insert --uri content://com.android.contacts/data --bind raw_contact_id:i:$rid --bind mimetype:s:vnd.android.cursor.item/phone_v2 --bind data1:s:` + shq(c.num) + ` --bind data2:i:2 >/dev/null 2>&1` + "\n")
	}
	for _, c := range calls {
		f := strings.Split(c, "|")
		if len(f) != 4 {
			continue
		}
		b.WriteString(fmt.Sprintf(`content insert --uri content://call_log/calls --bind number:s:%s --bind date:l:%s --bind duration:l:%s --bind type:i:%s --bind new:i:0 >/dev/null 2>&1`+"\n", f[0], f[1], f[2], f[3]))
	}
	b.WriteString("echo pp_life_ok\n")
	return b.String()
}

// shq 单引号包起来给 shell（联系人名含中文，数字号码也一并包）。
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var cnSurnames = []rune("李王张刘陈杨赵黄周吴徐孙胡朱高林何郭马罗梁宋郑谢韩唐冯于董萧程曹袁邓许傅沈曾彭吕苏卢蒋蔡贾丁魏薛叶阎余潘杜戴夏钟汪田任姜范方石姚谭廖邹熊金陆郝孔白崔康毛邱秦江史顾侯邵孟龙万段")
var cnGiven = []rune("伟芳娜秀英敏静丽强磊军洋勇艳杰娟涛明超秀兰霞平刚桂香文华金成飞红玉振国建民永健世广志义思福生龙元全胜学祥才发武新利清飞彬富顺信子杰涛昌成康星光天达安岩中茂进林有坚和彪博诚先敬雷震霖才梅欣雅琴云莲")

func cnName(r *rand.Rand) string {
	n := string(cnSurnames[r.Intn(len(cnSurnames))])
	gl := 1 + r.Intn(2) // 1~2 个名字
	for i := 0; i < gl; i++ {
		n += string(cnGiven[r.Intn(len(cnGiven))])
	}
	return n
}

func cnMobile(r *rand.Rand) string {
	pre := []byte{'3', '5', '7', '8', '9'}[r.Intn(5)]
	b := []byte("1" + string(pre))
	for i := 0; i < 9; i++ {
		b = append(b, byte('0'+r.Intn(10)))
	}
	return string(b)
}
