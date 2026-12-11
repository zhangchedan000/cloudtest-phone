package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/phones"
	"github.com/zhangchedan000/prism-phone/agent/internal/selfupdate"
)

// 2026-12-11 用户要求：AI 接口把管家能做的事都做成工具，连接器接一次就够；
// 每把钥匙实际能用哪些在管理页「细分权限」里勾（aisettings.go 的 act*），没勾的调用会被拒，改了马上生效。
// 这里是 mcp.go 原来 13 个工具之外新加的。

func init() {
	for name, cat := range map[string]string{
		"phone_info": actView, "get_clipboard": actView,
		"set_clipboard": actControl,
		"phone_restart": actPower, "phone_suspend": actPower,
		"set_location": actSim, "clear_location": actSim, "receive_sms": actSim, "shake": actSim,
		"install_apk_url": actApps, "uninstall_app": actApps,
		"push_file_url": actFiles,
		"list_proxies":  actProxy, "switch_proxy": actProxy,
		"update_phone": actEdit, "list_groups": actEdit,
		"list_models": actCreate, "create_phone": actCreate,
		"renew_phone": actReset, "reset_phone": actReset,
		"delete_phone": actDelete,
		"list_backups": actBackup, "backup_phone": actBackup, "restore_phone": actBackup,
	} {
		mcpToolCategory[name] = cat
	}
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	num := func(d string) map[string]any { return map[string]any{"type": "number", "description": d} }
	ph := map[string]any{"phone": pPhone}
	with := func(extra map[string]any) map[string]any {
		m := map[string]any{"phone": pPhone}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	ro := map[string]any{"readOnlyHint": true}
	danger := map[string]any{"destructiveHint": true}
	mcpTools = append(mcpTools,
		map[string]any{"name": "phone_info", "title": "手机详情", "description": "一台手机的详细信息：机型、安卓版本、状态、当前代理、分组、备注、是否带谷歌服务。",
			"inputSchema": schema(ph, "phone"), "annotations": ro},
		map[string]any{"name": "get_clipboard", "title": "读剪贴板", "description": "读手机剪贴板里的文字。",
			"inputSchema": schema(ph, "phone"), "annotations": ro},
		map[string]any{"name": "set_clipboard", "title": "写剪贴板", "description": "把文字放进手机剪贴板；paste=true 时顺便粘贴到当前输入框。",
			"inputSchema": schema(with(map[string]any{"text": str("文字"), "paste": map[string]any{"type": "boolean"}}), "phone", "text")},
		map[string]any{"name": "phone_restart", "title": "重启", "description": "重启一台手机（关机再开机，约 30~60 秒）。",
			"inputSchema": schema(ph, "phone")},
		map[string]any{"name": "phone_suspend", "title": "待机", "description": "让一台运行中的手机待机（冻住省内存，phone_start 秒恢复，登录和打开的 App 都保留）。",
			"inputSchema": schema(ph, "phone")},
		map[string]any{"name": "set_location", "title": "虚拟定位", "description": "给手机设一个 GPS 位置（纬度、经度），App 读到的定位就是这里。",
			"inputSchema": schema(with(map[string]any{"lat": num("纬度"), "lng": num("经度")}), "phone", "lat", "lng")},
		map[string]any{"name": "clear_location", "title": "关虚拟定位", "description": "关掉虚拟定位。",
			"inputSchema": schema(ph, "phone")},
		map[string]any{"name": "receive_sms", "title": "收短信", "description": "让手机「收到」一条短信（进短信 App、弹通知），测验证码类流程用。",
			"inputSchema": schema(with(map[string]any{"sender": str("发件号码"), "body": str("短信内容")}), "phone", "sender", "body")},
		map[string]any{"name": "shake", "title": "摇一摇", "description": "让手机抖一下，触发 App 的摇一摇。",
			"inputSchema": schema(ph, "phone")},
		map[string]any{"name": "install_apk_url", "title": "从网址装 APK", "description": "管家从网址下载 APK 并装到手机上（只能是公网 http/https 地址，最大 1GB）。",
			"inputSchema": schema(with(map[string]any{"url": str("APK 下载地址")}), "phone", "url")},
		map[string]any{"name": "uninstall_app", "title": "卸载应用", "description": "按包名卸载手机上的应用（包名从 list_apps 里拿）。",
			"inputSchema": schema(with(map[string]any{"package": str("包名")}), "phone", "package"), "annotations": danger},
		map[string]any{"name": "push_file_url", "title": "从网址传文件", "description": "管家从网址下载一个文件放进手机：dir=Download（下载目录，默认）或 DCIM（相册）。只能是公网 http/https 地址，最大 1GB。",
			"inputSchema": schema(with(map[string]any{"url": str("文件地址"), "dir": map[string]any{"type": "string", "enum": []string{"Download", "DCIM"}}, "name": str("存成的文件名（可不填）")}), "phone", "url")},
		map[string]any{"name": "list_proxies", "title": "代理列表", "description": "列出可用的代理：ID、名字、检测结果（出口 IP、国家、通不通）。",
			"inputSchema": schema(map[string]any{}), "annotations": ro},
		map[string]any{"name": "switch_proxy", "title": "换代理", "description": "给手机换一个代理（ID 或名字，从 list_proxies 拿）；开着的手机时区跟着换。",
			"inputSchema": schema(with(map[string]any{"proxy": str("代理 ID 或名字")}), "phone", "proxy")},
		map[string]any{"name": "list_groups", "title": "分组列表", "description": "列出手机分组（ID 和名字）。",
			"inputSchema": schema(map[string]any{}), "annotations": ro},
		map[string]any{"name": "update_phone", "title": "改手机信息", "description": "改手机的名字、备注、分组（只改给了的）。group 给分组 ID 或名字，空字符串 = 移出分组。",
			"inputSchema": schema(with(map[string]any{"name": str("新名字"), "note": str("备注"), "group": str("分组 ID 或名字")}), "phone")},
		map[string]any{"name": "list_models", "title": "机型列表", "description": "列出能新建的机型（ID、名字、支持的安卓版本）。",
			"inputSchema": schema(map[string]any{}), "annotations": ro},
		map[string]any{"name": "create_phone", "title": "新建手机", "description": "新建一台手机（建好是关机状态，再 phone_start）。model 用 list_models 的 ID 或名字，proxy 用 list_proxies 的 ID 或名字。",
			"inputSchema": schema(map[string]any{"name": str("名字"), "model": str("机型 ID 或名字"), "android_version": map[string]any{"type": "integer", "description": "安卓版本（不填用机型默认）"},
				"proxy": str("代理 ID 或名字"), "group": str("分组 ID 或名字（可不填）"), "gapps": map[string]any{"type": "boolean", "description": "带谷歌服务，默认 true"}, "note": str("备注")}, "name", "model", "proxy")},
		map[string]any{"name": "renew_phone", "title": "一键新机", "description": "重新随机这台手机的序列号、MAC、Android ID 等身份，机型、App 数据、代理都保留，重启后生效。",
			"inputSchema": schema(ph, "phone"), "annotations": danger},
		map[string]any{"name": "reset_phone", "title": "重置", "description": "清空手机里的 App、账号、相册（旧数据进回收站），参数和代理不变；android_version 给了就同时刷成那个版本。",
			"inputSchema": schema(with(map[string]any{"android_version": map[string]any{"type": "integer"}}), "phone"), "annotations": danger},
		map[string]any{"name": "delete_phone", "title": "删除手机", "description": "删除一台手机（数据先挪进服务器回收站）。",
			"inputSchema": schema(ph, "phone"), "annotations": danger},
		map[string]any{"name": "list_backups", "title": "备份列表", "description": "列出手机备份（ID、来自哪台、时间）。",
			"inputSchema": schema(map[string]any{}), "annotations": ro},
		map[string]any{"name": "backup_phone", "title": "备份", "description": "把这台手机整机数据备份一份（后台做，开着的会先关机、做完开回来）。",
			"inputSchema": schema(with(map[string]any{"note": str("备注")}), "phone")},
		map[string]any{"name": "restore_phone", "title": "从备份恢复", "description": "把一份备份恢复到这台手机（要同安卓版本、同谷歌服务设置；原数据进回收站）。",
			"inputSchema": schema(with(map[string]any{"backup_id": str("备份 ID（list_backups）")}), "phone", "backup_id"), "annotations": danger},
	)
}

// mcpExtra 处理新加的工具；不是新工具返回 handled=false。权限类别已经在 mcpCall 开头查过。
func (s *Server) mcpExtra(ctx context.Context, k aiKey, name string, a map[string]any) (res map[string]any, handled bool, err error) {
	str := func(key string) string { v, _ := a[key].(string); return strings.TrimSpace(v) }
	st := func() storeView { return storeView{s} }
	switch name {
	case "list_proxies":
		var b strings.Builder
		ps := s.store.Snapshot().Proxies
		fmt.Fprintf(&b, "共 %d 个代理：\n", len(ps))
		for _, p := range ps {
			if p.Protocol == "subscription" {
				continue
			}
			state := "没检测"
			if p.Check != nil {
				if p.Check.OK {
					state = fmt.Sprintf("通｜出口 %s｜%s", p.Check.ExitIP, p.Check.Country)
				} else {
					state = "不通"
				}
			}
			fmt.Fprintf(&b, "- ID %s｜%s｜%s\n", p.ID, p.Name, state)
		}
		return toolText(b.String()), true, nil
	case "list_groups":
		var b strings.Builder
		gs := s.store.Snapshot().Groups
		fmt.Fprintf(&b, "共 %d 个分组：\n", len(gs))
		for _, g := range gs {
			fmt.Fprintf(&b, "- ID %s｜%s\n", g.ID, g.Name)
		}
		return toolText(b.String()), true, nil
	case "list_models":
		var b strings.Builder
		ms := s.svc.Models()
		sort.Slice(ms, func(i, j int) bool { return ms[i].ID < ms[j].ID })
		fmt.Fprintf(&b, "共 %d 款机型：\n", len(ms))
		for _, m := range ms {
			fmt.Fprintf(&b, "- ID %s｜%v｜安卓 %v\n", m.ID, m.Values["marketName"], m.AndroidVersions)
		}
		return toolText(b.String()), true, nil
	case "list_backups":
		bs, err := s.svc.ListBackups()
		if err != nil {
			return nil, true, err
		}
		var b strings.Builder
		n := 0
		for _, x := range bs {
			if !k.canPhone(x.PhoneID, st().group(x.PhoneID)) && k.limited() {
				continue
			}
			n++
			fmt.Fprintf(&b, "- ID %s｜来自「%s」｜安卓 %d｜%s｜%s\n", x.ID, x.PhoneName, x.AndroidVersion, x.CreatedAt.Format("2006-01-02 15:04"), x.Note)
		}
		return toolText(fmt.Sprintf("共 %d 份备份：\n%s", n, b.String())), true, nil
	case "create_phone":
		req := phones.CreateRequest{Name: str("name"), Note: str("note"), Gapps: true}
		if g, ok := a["gapps"].(bool); ok {
			req.Gapps = g
		}
		if v, err := argInt(a, "android_version", 0); err == nil {
			req.AndroidVersion = v
		}
		if req.ModelID, err = s.findModel(str("model")); err != nil {
			return nil, true, err
		}
		if req.ProxyID, err = s.findProxy(str("proxy")); err != nil {
			return nil, true, err
		}
		if g := str("group"); g != "" {
			if req.GroupID, err = s.findGroup(g); err != nil {
				return nil, true, err
			}
		}
		if req.AndroidVersion == 0 {
			for _, m := range s.svc.Models() {
				if m.ID == req.ModelID && len(m.AndroidVersions) > 0 {
					req.AndroidVersion = m.AndroidVersions[len(m.AndroidVersions)-1]
				}
			}
		}
		p, err := s.svc.Create(req)
		if err != nil {
			return nil, true, err
		}
		// 限了手机范围的钥匙：自己建的手机自动加进它的范围，不然建完就管不到了
		if k.ID != "" && k.limited() && !k.canPhone(p.ID, p.GroupID) {
			_, _ = s.withKey(k.ID, func(kk *aiKey) error { kk.Phones = append(kk.Phones, p.ID); return nil })
		}
		return toolText(fmt.Sprintf("已新建「%s」（ID %s，安卓 %d），现在是关机状态，用 phone_start 开机。", p.Name, p.ID, p.AndroidVersion)), true, nil
	}
	if _, ok := mcpToolCategory[name]; !ok || !isExtraPhoneTool(name) {
		return nil, false, nil
	}

	// 下面都是对某一台手机的
	p, err := s.resolvePhone(ctx, a["phone"])
	if err != nil {
		return nil, true, err
	}
	if !k.canPhone(p.ID, p.GroupID) {
		return nil, true, fmt.Errorf("这把钥匙不能操作手机「%s」（权限里没给这台）", p.Name)
	}
	id := p.ID
	busy := func() error {
		if s.svc.JobRunning(id) {
			return fmt.Errorf("「%s」正在备份或恢复，等它做完再操作", p.Name)
		}
		return nil
	}
	done := func(msg string) (map[string]any, bool, error) { return toolText(msg), true, nil }
	switch name {
	case "phone_info":
		snap := s.store.Snapshot()
		proxy, group := "无", "未分组"
		for _, x := range snap.Proxies {
			if x.ID == p.ProxyID {
				proxy = x.Name
				if x.Check != nil && x.Check.OK {
					proxy += fmt.Sprintf("（出口 %s，%s）", x.Check.ExitIP, x.Check.Country)
				}
			}
		}
		for _, g := range snap.Groups {
			if g.ID == p.GroupID {
				group = g.Name
			}
		}
		model := p.ModelID
		for _, m := range s.svc.Models() {
			if m.ID == p.ModelID {
				model = fmt.Sprintf("%v（%s）", m.Values["marketName"], m.ID)
			}
		}
		return done(fmt.Sprintf("「%s」ID %s\n状态：%s\n机型：%s\n安卓：%d\n谷歌服务：%v\n代理：%s\n分组：%s\n备注：%s",
			p.Name, p.ID, p.Status, model, p.AndroidVersion, p.Gapps, proxy, group, p.Note))
	case "get_clipboard":
		t, err := s.svc.GetClipboard(ctx, id)
		if err != nil {
			return nil, true, err
		}
		return done("剪贴板：" + t)
	case "set_clipboard":
		paste, _ := a["paste"].(bool)
		if err := s.svc.SetClipboard(ctx, id, str("text"), paste); err != nil {
			return nil, true, err
		}
		return done("已写进剪贴板")
	case "phone_restart":
		if err := busy(); err != nil {
			return nil, true, err
		}
		if err := s.svc.Stop(ctx, id); err != nil {
			return nil, true, err
		}
		if err := s.svc.Start(ctx, id); err != nil {
			return nil, true, err
		}
		s.mcp.scaleMu.Lock()
		delete(s.mcp.scale, id)
		s.mcp.scaleMu.Unlock()
		return done(fmt.Sprintf("「%s」重启了（安卓完全起来还要几十秒）", p.Name))
	case "phone_suspend":
		if err := busy(); err != nil {
			return nil, true, err
		}
		if err := s.svc.Suspend(ctx, id); err != nil {
			return nil, true, err
		}
		return done(fmt.Sprintf("「%s」已待机", p.Name))
	case "set_location":
		lat, ok1 := a["lat"].(float64)
		lng, ok2 := a["lng"].(float64)
		if !ok1 || !ok2 {
			return nil, true, errors.New("要给 lat、lng（数字）")
		}
		if err := s.svc.SetLocation(ctx, id, lat, lng); err != nil {
			return nil, true, err
		}
		return done(fmt.Sprintf("定位已设到 %.5f, %.5f", lat, lng))
	case "clear_location":
		if err := s.svc.ClearLocation(ctx, id); err != nil {
			return nil, true, err
		}
		return done("虚拟定位已关")
	case "receive_sms":
		if err := s.svc.SendSMS(ctx, id, str("sender"), str("body")); err != nil {
			return nil, true, err
		}
		return done("短信已送到手机")
	case "shake":
		if err := s.svc.Shake(ctx, id); err != nil {
			return nil, true, err
		}
		return done("摇了一下")
	case "install_apk_url", "push_file_url":
		body, fname, err := fetchPublic(ctx, str("url"))
		if err != nil {
			return nil, true, err
		}
		defer body.Close()
		if name == "install_apk_url" {
			if !strings.HasSuffix(strings.ToLower(fname), ".apk") {
				fname += ".apk"
			}
			out, err := s.svc.InstallAPK(ctx, id, fname, body)
			if err != nil {
				return nil, true, err
			}
			return done("已安装：" + strings.TrimSpace(out))
		}
		if n := str("name"); n != "" {
			fname = n
		}
		dir := str("dir")
		if dir == "" {
			dir = "Download"
		}
		remote, err := s.svc.UploadFile(ctx, id, dir, fname, body)
		if err != nil {
			return nil, true, err
		}
		return done("已放到手机 " + remote)
	case "uninstall_app":
		if err := s.svc.UninstallApp(ctx, id, str("package")); err != nil {
			return nil, true, err
		}
		return done("已卸载 " + str("package"))
	case "switch_proxy":
		pid, err := s.findProxy(str("proxy"))
		if err != nil {
			return nil, true, err
		}
		if _, err := s.svc.SwitchProxy(ctx, id, pid); err != nil {
			return nil, true, err
		}
		return done(fmt.Sprintf("「%s」已换代理", p.Name))
	case "update_phone":
		var req phones.SaveRequest
		if v, ok := a["name"].(string); ok && strings.TrimSpace(v) != "" {
			n := strings.TrimSpace(v)
			req.Name = &n
		}
		if v, ok := a["note"].(string); ok {
			req.Note = &v
		}
		if v, ok := a["group"].(string); ok {
			g := ""
			if strings.TrimSpace(v) != "" {
				if g, err = s.findGroup(v); err != nil {
					return nil, true, err
				}
			}
			req.GroupID = &g
		}
		if req.Name == nil && req.Note == nil && req.GroupID == nil {
			return nil, true, errors.New("没给要改的（name / note / group）")
		}
		if err := s.svc.Save(id, req); err != nil {
			return nil, true, err
		}
		return done("已保存")
	case "renew_phone":
		if err := s.svc.Renew(id); err != nil {
			return nil, true, err
		}
		return done(fmt.Sprintf("「%s」身份已重新生成，重启后生效", p.Name))
	case "reset_phone":
		if err := busy(); err != nil {
			return nil, true, err
		}
		v, _ := argInt(a, "android_version", 0)
		if err := s.svc.Reset(ctx, id, phones.ResetRequest{AndroidVersion: v}); err != nil {
			return nil, true, err
		}
		return done(fmt.Sprintf("「%s」已重置（旧数据在回收站）", p.Name))
	case "delete_phone":
		if err := busy(); err != nil {
			return nil, true, err
		}
		if err := s.svc.Delete(ctx, id); err != nil {
			return nil, true, err
		}
		s.pruneGonePhones()
		return done(fmt.Sprintf("「%s」已删除（数据在服务器回收站）", p.Name))
	case "backup_phone":
		if err := s.svc.StartBackup(id, str("note")); err != nil {
			return nil, true, err
		}
		return done(fmt.Sprintf("「%s」开始备份了（后台做，用 list_backups 看结果）", p.Name))
	case "restore_phone":
		if err := s.svc.StartRestore(id, str("backup_id")); err != nil {
			return nil, true, err
		}
		return done(fmt.Sprintf("「%s」开始从备份恢复（后台做）", p.Name))
	}
	return nil, false, nil
}

func isExtraPhoneTool(name string) bool {
	switch name {
	case "phone_info", "get_clipboard", "set_clipboard", "phone_restart", "phone_suspend", "set_location", "clear_location",
		"receive_sms", "shake", "install_apk_url", "push_file_url", "uninstall_app", "switch_proxy", "update_phone",
		"renew_phone", "reset_phone", "delete_phone", "backup_phone", "restore_phone":
		return true
	}
	return false
}

type storeView struct{ s *Server }

func (v storeView) group(phoneID string) string {
	for _, p := range v.s.store.Snapshot().Phones {
		if p.ID == phoneID {
			return p.GroupID
		}
	}
	return ""
}

func (s *Server) findProxy(key string) (string, error) {
	if key == "" {
		return "", errors.New("要指定代理（ID 或名字，用 list_proxies 看）")
	}
	var hit []string
	for _, p := range s.store.Snapshot().Proxies {
		if p.ID == key {
			return p.ID, nil
		}
		if strings.EqualFold(p.Name, key) {
			hit = append(hit, p.ID)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	if len(hit) > 1 {
		return "", fmt.Errorf("有 %d 个代理都叫「%s」，请用 ID", len(hit), key)
	}
	return "", fmt.Errorf("找不到代理「%s」", key)
}

func (s *Server) findGroup(key string) (string, error) {
	key = strings.TrimSpace(key)
	for _, g := range s.store.Snapshot().Groups {
		if g.ID == key || strings.EqualFold(g.Name, key) {
			return g.ID, nil
		}
	}
	return "", fmt.Errorf("找不到分组「%s」（用 list_groups 看）", key)
}

func (s *Server) findModel(key string) (string, error) {
	if key == "" {
		return "", errors.New("要指定机型（用 list_models 看）")
	}
	for _, m := range s.svc.Models() {
		if m.ID == key || strings.EqualFold(fmt.Sprint(m.Values["marketName"]), key) {
			return m.ID, nil
		}
	}
	return "", fmt.Errorf("找不到机型「%s」（用 list_models 看）", key)
}

const fetchMax = 1 << 30

// fetchPublic 下载一个公网文件（给 AI 的「从网址装 APK / 传文件」用）：只许 http/https，
// 目标解析出来是内网 / 本机地址的一律拒（不让 AI 借管家去摸局域网）。先直连，不通再走管家出口代理。
func fetchPublic(ctx context.Context, raw string) (io.ReadCloser, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, "", errors.New("要给 http / https 地址")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	if err != nil || len(ips) == 0 {
		return nil, "", fmt.Errorf("域名解析不了：%s", u.Hostname())
	}
	for _, ip := range ips {
		if ip.IP.IsLoopback() || ip.IP.IsPrivate() || ip.IP.IsLinkLocalUnicast() || ip.IP.IsUnspecified() || ip.IP.IsMulticast() {
			return nil, "", errors.New("只能下载公网地址的文件")
		}
	}
	name := path.Base(u.Path)
	if name == "" || name == "/" || name == "." {
		name = "download"
	}
	get := func(c *http.Client) (io.ReadCloser, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
		}
		if resp.ContentLength > fetchMax {
			resp.Body.Close()
			return nil, errors.New("文件太大（最多 1GB）")
		}
		return struct {
			io.Reader
			io.Closer
		}{io.LimitReader(resp.Body, fetchMax), resp.Body}, nil
	}
	noRedirectToLAN := func(req *http.Request, _ []*http.Request) error {
		if ip := net.ParseIP(req.URL.Hostname()); ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
			return errors.New("不许跳转到内网地址")
		}
		return nil
	}
	direct := &http.Client{Timeout: 10 * time.Minute, CheckRedirect: noRedirectToLAN}
	body, err := get(direct)
	if err == nil {
		return body, name, nil
	}
	if selfupdate.OutProxy != "" && ctx.Err() == nil {
		if pu, perr := url.Parse(selfupdate.OutProxy); perr == nil {
			c := &http.Client{Timeout: 10 * time.Minute, CheckRedirect: noRedirectToLAN, Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
			if b, e2 := get(c); e2 == nil {
				return b, name, nil
			}
		}
	}
	return nil, "", err
}
