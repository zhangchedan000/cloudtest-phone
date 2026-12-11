package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/phones"
)

// 管理类工具（2026-12-11 用户要求）：管理页上能做的事，AI 接口这边也全部接上——
// 「先接上，权限先不给；以后要给就在钥匙里勾，不用为了加一个权限把连接器删了重建」。
// 新的权限类别（aisettings.go 的 actLogs…actAIAdmin）默认都不勾，「能编辑」预设也不含它们。
//
// 做法：这些工具在进程内直接调管理页用的同一套接口（routes()），参数照接口的 JSON 字段传，
// 行为、校验、操作记录都和管理页一致，不另写一份逻辑。涉及某台手机的，照样先查这把钥匙能不能管这台。
// 麦克风没接：它是管理页实时推的声音流，一问一答的 AI 用不上。

type routeTool struct {
	name, title, desc, cat string
	method, path           string // 路径里的 {phone} / {proxy} / {group} / {key} / {backup} 由下面解析成 ID；其它 {x} 直接取参数 x
	props                  map[string]any
	required               []string
	query                  []string // 放进 URL 查询串的参数
	ro, danger             bool
	secret                 bool          // 返回里带口令 / token 的字段打码（新建 / 换口令除外）
	timeout                time.Duration // 默认 3 分钟
	// body 自定义请求体；nil = 除路径、查询串之外的参数原样当 JSON 发。
	body func(s *Server, a map[string]any) (any, error)
}

var routeTools []routeTool

func init() {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	num := func(d string) map[string]any { return map[string]any{"type": "number", "description": d} }
	boolean := func(d string) map[string]any { return map[string]any{"type": "boolean", "description": d} }
	strs := func(d string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": d}
	}
	pProxy := str("代理 ID 或名字（list_proxies）")
	pGroup := str("分组 ID 或名字（list_groups）")
	pKey := str("钥匙 ID 或名字（ai_info）")
	ph := map[string]any{"phone": pPhone}
	with := func(extra map[string]any) map[string]any {
		m := map[string]any{"phone": pPhone}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	only := func(keys ...string) func(s *Server, a map[string]any) (any, error) {
		return func(_ *Server, a map[string]any) (any, error) {
			m := map[string]any{}
			for _, k := range keys {
				if v, ok := a[k]; ok {
					m[k] = v
				}
			}
			return m, nil
		}
	}

	routeTools = []routeTool{
		// —— 看日志 ——
		{name: "phone_logs", title: "手机系统日志", cat: actLogs, method: "GET", path: "/api/phones/{phone}/logs", query: []string{"lines", "level"}, ro: true,
			desc:  "手机里最近的安卓日志（logcat），排查 App 闪退、开不了机用。level：V/D/I/W/E（默认 W，只看警告和错误）；lines 默认 300，最多 2000。手机要开着。",
			props: with(map[string]any{"lines": num("行数"), "level": map[string]any{"type": "string", "enum": []string{"V", "D", "I", "W", "E"}}}), required: []string{"phone"}},
		{name: "agent_events", title: "管家日志", cat: actLogs, method: "GET", path: "/api/events", query: []string{"n", "cat", "level"}, ro: true,
			desc:  "管家的运行日志和操作记录（就是管理页「日志」页的内容）。cat：op 操作记录 / phone 手机 / net 网络和代理 / system 系统；level：info / warn / error；n 默认 200。",
			props: map[string]any{"n": num("条数"), "cat": map[string]any{"type": "string", "enum": []string{"op", "phone", "net", "system"}}, "level": map[string]any{"type": "string", "enum": []string{"info", "warn", "error"}}}},

		{name: "clear_agent_events", title: "清空管家日志", cat: actLogs, method: "DELETE", path: "/api/events", danger: true,
			desc: "清空管家日志（日志页的内容），清了找不回。", props: map[string]any{}},

		// —— 管理代理 ——
		{name: "add_proxy", title: "新增代理", cat: actProxyAdmin, method: "POST", path: "/api/proxies",
			desc:  "新增一个代理。address 是代理地址或分享链接（socks5://、http://、vless://、trojan:// 等）。",
			props: map[string]any{"name": str("名字"), "address": str("代理地址 / 分享链接"), "note": str("备注")}, required: []string{"name", "address"}, body: only("name", "address", "note")},
		{name: "import_proxies", title: "导入订阅", cat: actProxyAdmin, method: "POST", path: "/api/proxies/import",
			desc:  "导入订阅：给订阅地址 url（之后会自动更新），或直接给 text（订阅内容 / 多行分享链接）。",
			props: map[string]any{"url": str("订阅地址"), "text": str("订阅内容或多行分享链接"), "note": str("备注")}, body: only("url", "text", "note")},
		{name: "update_proxy", title: "修改代理", cat: actProxyAdmin, method: "PUT", path: "/api/proxies/{proxy}",
			desc:  "改一个代理的名字、地址、备注（只改给了的）。",
			props: map[string]any{"proxy": pProxy, "name": str("新名字"), "address": str("新地址"), "note": str("备注")}, required: []string{"proxy"},
			body: func(s *Server, a map[string]any) (any, error) {
				id, err := s.findProxy(argStr(a, "proxy"))
				if err != nil {
					return nil, err
				}
				for _, p := range s.store.Snapshot().Proxies {
					if p.ID == id {
						m := map[string]any{"name": p.Name, "address": p.Address, "protocol": p.Protocol, "note": p.Note}
						for _, k := range []string{"name", "address", "note"} {
							if v, ok := a[k].(string); ok {
								m[k] = v
								if k == "address" {
									m["protocol"] = ""
								}
							}
						}
						return m, nil
					}
				}
				return nil, errors.New("找不到这个代理")
			}},
		{name: "delete_proxy", title: "删除代理", cat: actProxyAdmin, method: "DELETE", path: "/api/proxies/{proxy}", danger: true,
			desc: "删除一个代理（有手机在用的删不了）。", props: map[string]any{"proxy": pProxy}, required: []string{"proxy"}},
		{name: "check_proxy", title: "检测代理", cat: actProxyAdmin, method: "POST", path: "/api/proxies/{proxy}/check", timeout: 2 * time.Minute,
			desc: "检测一个代理通不通：出口 IP、国家、延迟。", props: map[string]any{"proxy": pProxy}, required: []string{"proxy"}},
		{name: "refresh_subscription", title: "更新订阅", cat: actProxyAdmin, method: "POST", path: "/api/proxies/{proxy}/refresh",
			desc: "立刻更新一个订阅（proxy 给订阅那一条的 ID 或名字）。", props: map[string]any{"proxy": pProxy}, required: []string{"proxy"}},

		// —— 管理分组 ——
		{name: "create_group", title: "新建分组", cat: actGroups, method: "POST", path: "/api/groups",
			desc: "新建一个手机分组。", props: map[string]any{"name": str("分组名"), "color": str("颜色（可不填）")}, required: []string{"name"}, body: only("name", "color")},
		{name: "rename_group", title: "改分组", cat: actGroups, method: "PUT", path: "/api/groups/{group}",
			desc: "给分组改名 / 换颜色。", props: map[string]any{"group": pGroup, "name": str("新名字"), "color": str("颜色（可不填）")}, required: []string{"group", "name"}, body: only("name", "color")},
		{name: "delete_group", title: "删除分组", cat: actGroups, method: "DELETE", path: "/api/groups/{group}", danger: true,
			desc: "删除一个分组（里面的手机不删，变成未分组）。", props: map[string]any{"group": pGroup}, required: []string{"group"}},

		// —— 改机型参数 ——
		{name: "list_param_fields", title: "参数项说明", cat: actParams, method: "GET", path: "/api/fields", ro: true,
			desc: "列出手机能改的所有参数项（键名、说明、可选值），set_phone_params 的 fields 用这里的键名。", props: map[string]any{}},
		{name: "set_phone_params", title: "改机型参数", cat: actParams, method: "PUT", path: "/api/phones/{phone}",
			desc:  "改手机的机型参数（只改给了的）：fields 是 {键名: {\"mode\": \"fixed\"|\"random\"|\"model\", \"value\": \"…\"}}（键名见 list_param_fields）；model 换机型；gapps 带不带谷歌服务（下次开机生效）；adb 开关 USB 调试（马上生效）。多数参数下次开机生效。",
			props: with(map[string]any{"fields": map[string]any{"type": "object", "description": "参数"}, "model": str("机型 ID 或名字"), "gapps": boolean("带谷歌服务"), "adb": boolean("USB 调试")}), required: []string{"phone"},
			body: func(s *Server, a map[string]any) (any, error) {
				m := map[string]any{}
				for _, k := range []string{"fields", "gapps", "adb"} {
					if v, ok := a[k]; ok {
						m[k] = v
					}
				}
				if mv := argStr(a, "model"); mv != "" {
					id, err := s.findModel(mv)
					if err != nil {
						return nil, err
					}
					m["modelId"] = id
				}
				if len(m) == 0 {
					return nil, errors.New("没给要改的（fields / model / gapps / adb）")
				}
				return m, nil
			}},
		{name: "authorize_adb", title: "授权电脑 ADB", cat: actParams, method: "POST", path: "/api/phones/{phone}/adb-key",
			desc: "把电脑的 ADB 公钥（adbkey.pub 的内容）加进手机，之后 adb connect 不再提示未授权（要先 set_phone_params 打开 adb）。", props: with(map[string]any{"key": str("adbkey.pub 内容")}), required: []string{"phone", "key"}, body: only("key")},
		{name: "import_params", title: "导入真机参数", cat: actParams, method: "POST", path: "/api/phones/{phone}/import-params",
			desc: "把真机导出的参数（getprop 的输出）导进这台手机。", props: with(map[string]any{"dump": str("getprop 输出全文")}), required: []string{"phone", "dump"}, body: only("dump")},

		// —— 同类操作并进原来的权限 ——
		{name: "pin_phone", title: "置顶 / 常驻", cat: actEdit, method: "POST", path: "/api/phones/{phone}/pin",
			desc: "置顶这台手机（常驻，不被自动下沉）；pinned=false 取消。", props: with(map[string]any{"pinned": boolean("是否置顶")}), required: []string{"phone", "pinned"}, body: only("pinned")},
		{name: "get_location", title: "看虚拟定位", cat: actSim, method: "GET", path: "/api/phones/{phone}/location", ro: true,
			desc: "看这台手机现在的虚拟定位（没开就是空）。", props: ph, required: []string{"phone"}},
		{name: "phone_hibernate", title: "休眠", cat: actPower, method: "POST", path: "/api/phones/{phone}/hibernate",
			desc: "让手机休眠（比待机更省：内存也放掉，恢复要多等一会，App 状态保留）。", props: ph, required: []string{"phone"}},

		// —— 摄像头画面 ——
		{name: "clear_camera_image", title: "摄像头恢复默认", cat: actMedia, method: "DELETE", path: "/api/phones/{phone}/camera-frame",
			desc: "摄像头不再放自定义图片，恢复默认画面。", props: ph, required: []string{"phone"}},

		// —— 删备份和回收站 ——
		{name: "delete_backup", title: "删除备份", cat: actCleanup, method: "DELETE", path: "/api/backups/{backup}", danger: true,
			desc: "删除一份备份（ID 用 list_backups 看）。", props: map[string]any{"backup_id": str("备份 ID")}, required: []string{"backup_id"}},
		{name: "list_trash", title: "回收站", cat: actCleanup, method: "GET", path: "/api/trash", ro: true,
			desc: "看服务器回收站（删掉 / 重置的手机数据先放这里）。", props: map[string]any{}},
		{name: "delete_trash", title: "清回收站一项", cat: actCleanup, method: "DELETE", path: "/api/trash/{name}", danger: true,
			desc: "彻底删掉回收站里的一项（name 用 list_trash 看），删了找不回。", props: map[string]any{"name": str("回收站里的名字")}, required: []string{"name"}},

		// —— 导入机型 ——
		{name: "reload_models", title: "重新读机型", cat: actModels, method: "POST", path: "/api/models/reload",
			desc: "重新读一遍机型目录（手动放了机型文件之后用）。", props: map[string]any{}},

		// —— 主机和系统 ——
		{name: "set_host_name", title: "改主机名", cat: actSystem, method: "PUT", path: "/api/host",
			desc: "改这台服务器在管理页显示的名字。", props: map[string]any{"name": str("名字（1~40 字）")}, required: []string{"name"}, body: only("name")},
		{name: "set_oled", title: "正面小屏", cat: actSystem, method: "POST", path: "/api/oled",
			desc: "开 / 关板子正面的小屏。", props: map[string]any{"on": boolean("开")}, required: []string{"on"}, body: only("on")},
		{name: "set_net_freeze", title: "断网冻结", cat: actSystem, method: "POST", path: "/api/net-freeze",
			desc: "开 / 关「断网冻结」（代理断了时冻住手机，不让它走本机网络）。", props: map[string]any{"on": boolean("开")}, required: []string{"on"}, body: only("on")},
		{name: "set_auto_sink", title: "自动下沉", cat: actSystem, method: "POST", path: "/api/auto-sink",
			desc: "开 / 关「自动下沉」（长时间没人用的手机自动待机 / 休眠省资源）。", props: map[string]any{"on": boolean("开")}, required: []string{"on"}, body: only("on")},
		{name: "do_update", title: "在线升级管家", cat: actSystem, method: "POST", path: "/api/update", danger: true, timeout: 10 * time.Minute,
			desc: "把管家在线升级到最新版（先用 system_status 看有没有新版本）。升级时管家会重启十几秒，AI 连接会断一下。", props: map[string]any{}},
		{name: "list_servers", title: "服务器列表", cat: actSystem, method: "GET", path: "/api/servers", ro: true, secret: true,
			desc: "列出管理页里接入的其它服务器。", props: map[string]any{}},
		{name: "add_server", title: "接入服务器", cat: actSystem, method: "POST", path: "/api/servers", timeout: time.Minute,
			desc: "把另一台服务器接进管理页（要它的地址和口令 PP_TOKEN）。", props: map[string]any{"name": str("名字"), "url": str("地址"), "token": str("那台的口令")}, required: []string{"url", "token"}, body: only("name", "url", "token")},
		{name: "update_server", title: "改服务器", cat: actSystem, method: "PUT", path: "/api/servers/{id}", timeout: time.Minute,
			desc: "改接入的服务器（名字 / 地址 / 口令）。", props: map[string]any{"id": str("服务器 ID（list_servers）"), "name": str("名字"), "url": str("地址"), "token": str("口令")}, required: []string{"id"}, body: only("name", "url", "token")},
		{name: "delete_server", title: "移除服务器", cat: actSystem, method: "DELETE", path: "/api/servers/{id}", danger: true,
			desc: "从管理页移除一台接入的服务器（那台本身不受影响）。", props: map[string]any{"id": str("服务器 ID")}, required: []string{"id"}},

		// —— 管理 API 和钥匙 ——
		{name: "ai_info", title: "API 设置和钥匙", cat: actAIAdmin, method: "GET", path: "/api/ai", ro: true, secret: true,
			desc: "看 API 设置：开没开、连接地址、外网入口状态、所有钥匙（名字、能用的手机、权限、有效期、最近使用；口令打码）。", props: map[string]any{}},
		{name: "set_ai_enabled", title: "开关 AI 控制", cat: actAIAdmin, method: "PUT", path: "/api/ai", danger: true,
			desc: "开 / 关「允许 AI 控制手机」。关了之后所有 AI（包括你自己）马上都连不上，只能去管理页打开。", props: map[string]any{"enabled": boolean("开")}, required: []string{"enabled"}, body: only("enabled")},
		{name: "set_ai_tunnel", title: "外网入口", cat: actAIAdmin, method: "POST", path: "/api/ai/tunnel", danger: true, timeout: time.Minute,
			desc: "开 / 关 AI 的外网入口（关了 Claude 网页版 / App 就连不上）。", props: map[string]any{"on": boolean("开")}, required: []string{"on"}, body: only("on")},
		{name: "create_ai_key", title: "新建钥匙", cat: actAIAdmin, method: "POST", path: "/api/ai/keys",
			desc:  "新建一把钥匙，返回里有完整口令。actions 是权限（view/control/power/sim/apps/files/proxy/edit/create/reset/delete/backup/logs/proxy_admin/groups/params/media/cleanup/models/system/ai_admin，不给 = 只能操作）；phones / groups 限定能用的手机，都不给 = 全部；days 有效天数，不给 = 永久。",
			props: map[string]any{"name": str("名字（不给按序号）"), "actions": strs("权限"), "phones": strs("手机 ID"), "groups": strs("分组 ID"), "days": num("有效天数")}, body: only("name", "actions", "phones", "groups", "days")},
		{name: "update_ai_key", title: "改钥匙", cat: actAIAdmin, method: "PUT", path: "/api/ai/keys/{key}",
			desc:  "改一把钥匙（只改给了的）：name、actions、phones、groups、days（有效天数，0 = 永久）、disabled（停用）。",
			props: map[string]any{"key": pKey, "name": str("名字"), "actions": strs("权限"), "phones": strs("手机 ID"), "groups": strs("分组 ID"), "days": num("有效天数"), "disabled": boolean("停用")}, required: []string{"key"},
			body: only("name", "actions", "phones", "groups", "days", "disabled")},
		{name: "rotate_ai_key", title: "换钥匙口令", cat: actAIAdmin, method: "POST", path: "/api/ai/keys/{key}/rotate", danger: true,
			desc: "给一把钥匙换新口令，旧口令马上失效（返回里有新口令）。", props: map[string]any{"key": pKey}, required: []string{"key"}},
		{name: "delete_ai_key", title: "删除钥匙", cat: actAIAdmin, method: "DELETE", path: "/api/ai/keys/{key}", danger: true,
			desc: "删除一把钥匙，用它的 AI 马上连不上。", props: map[string]any{"key": pKey}, required: []string{"key"}},
		{name: "clear_ai_log", title: "清空 AI 日志", cat: actAIAdmin, method: "DELETE", path: "/api/ai/log", danger: true,
			desc: "清空 AI 操作日志，清了找不回。", props: map[string]any{}},
		{name: "ai_log", title: "AI 操作日志", cat: actAIAdmin, method: "GET", path: "/api/ai/log", query: []string{"n", "key"}, ro: true,
			desc: "看 AI 的操作记录（哪把钥匙、什么时候、做了什么、成没成）。key 给钥匙 ID 只看那把；n 默认 200。", props: map[string]any{"n": num("条数"), "key": str("钥匙 ID")}},
	}

	// 自己写逻辑的（下载网址 / 汇总多个接口）
	custom := []struct {
		name, cat string
		tool      map[string]any
	}{
		{"get_phone_params", actParams, map[string]any{"name": "get_phone_params", "title": "看机型参数", "description": "看一台手机现在的机型参数（每项的设置方式和实际值）、机型、谷歌服务、ADB。",
			"inputSchema": schema(ph, "phone"), "annotations": map[string]any{"readOnlyHint": true}}},
		{"set_camera_image", actMedia, map[string]any{"name": "set_camera_image", "title": "摄像头放图片", "description": "从网址下载一张图片（jpg/png，只能公网地址），之后 App 打开摄像头看到的就是这张图（扫码、拍照测试用）。",
			"inputSchema": schema(with(map[string]any{"url": str("图片地址")}), "phone", "url")}},
		{"batch_install_apk_url", actApps, map[string]any{"name": "batch_install_apk_url", "title": "批量装 APK", "description": "从网址下载一个 APK，一次装到多台手机上（只下载一次）。phones 给手机 ID 或名字。",
			"inputSchema": schema(map[string]any{"phones": strs("手机 ID 或名字"), "url": str("APK 下载地址")}, "phones", "url")}},
		{"batch_push_file_url", actFiles, map[string]any{"name": "batch_push_file_url", "title": "批量传文件", "description": "从网址下载一个文件，一次放进多台手机：dir=Download（默认）或 DCIM（相册）。",
			"inputSchema": schema(map[string]any{"phones": strs("手机 ID 或名字"), "url": str("文件地址"), "dir": map[string]any{"type": "string", "enum": []string{"Download", "DCIM"}}, "name": str("存成的文件名（可不填）")}, "phones", "url")}},
		{"import_model_url", actModels, map[string]any{"name": "import_model_url", "title": "导入机型", "description": "从网址下载机型包（和管理页「导入机型」用的文件一样）并导入。",
			"inputSchema": schema(map[string]any{"url": str("机型包地址")}, "url")}},
		{"system_status", actSystem, map[string]any{"name": "system_status", "title": "主机和系统状态", "description": "主机信息（名字、内存、硬盘、显卡、能开几台）、正面小屏、断网冻结、自动下沉开没开、有没有新版本。",
			"inputSchema": schema(map[string]any{}), "annotations": map[string]any{"readOnlyHint": true}}},
	}

	for _, t := range routeTools {
		mcpToolCategory[t.name] = t.cat
		tool := map[string]any{"name": t.name, "title": t.title, "description": t.desc, "inputSchema": schema(t.props, t.required...)}
		switch {
		case t.ro:
			tool["annotations"] = map[string]any{"readOnlyHint": true}
		case t.danger:
			tool["annotations"] = map[string]any{"destructiveHint": true}
		}
		mcpTools = append(mcpTools, tool)
	}
	for _, c := range custom {
		mcpToolCategory[c.name] = c.cat
		mcpTools = append(mcpTools, c.tool)
	}
}

func argStr(a map[string]any, k string) string { v, _ := a[k].(string); return strings.TrimSpace(v) }

var pathVar = regexp.MustCompile(`\{([a-z_]+)\}`)

// innerHandler 进程内调接口用（不走登录；带操作记录，日志页里能看到）。
func (s *Server) innerHandler() http.Handler {
	s.innerOnce.Do(func() { s.inner = s.logOps(s.routes()) })
	return s.inner
}

// callRoute 在进程内调一个管理接口，返回状态码和响应体。
func (s *Server) callRoute(ctx context.Context, method, path string, body any) (int, []byte) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd).WithContext(ctx)
	req.RemoteAddr = "127.0.0.1:0"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-PP-Src", "AI")
	rec := httptest.NewRecorder()
	s.innerHandler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// mcpAdmin 处理管理类工具；不是返回 handled=false。权限类别已在 mcpCall 开头查过。
func (s *Server) mcpAdmin(ctx context.Context, k aiKey, name string, a map[string]any) (map[string]any, bool, error) {
	if res, ok, err := s.mcpAdminCustom(ctx, k, name, a); ok {
		return res, true, err
	}
	var t *routeTool
	for i := range routeTools {
		if routeTools[i].name == name {
			t = &routeTools[i]
		}
	}
	if t == nil {
		return nil, false, nil
	}
	used := map[string]bool{}
	var perr error
	path := pathVar.ReplaceAllStringFunc(t.path, func(m string) string {
		v := m[1 : len(m)-1]
		var id string
		var err error
		switch v {
		case "phone":
			used["phone"] = true
			var p phonesView
			p, err = s.scopedPhone(ctx, k, a["phone"])
			id = p.ID
		case "proxy":
			used["proxy"] = true
			id, err = s.findProxy(argStr(a, "proxy"))
		case "group":
			used["group"] = true
			id, err = s.findGroup(argStr(a, "group"))
		case "key":
			used["key"] = true
			id, err = s.findAIKey(argStr(a, "key"))
		case "backup":
			used["backup_id"] = true
			id, err = s.scopedBackup(k, argStr(a, "backup_id"))
		default:
			used[v] = true
			id = argStr(a, v)
			if id == "" {
				err = fmt.Errorf("要给 %s", v)
			}
		}
		if err != nil && perr == nil {
			perr = err
		}
		return url.PathEscape(id)
	})
	if perr != nil {
		return nil, true, perr
	}
	if len(t.query) > 0 {
		q := url.Values{}
		for _, qk := range t.query {
			used[qk] = true
			if v, ok := a[qk]; ok && v != nil && fmt.Sprint(v) != "" {
				switch x := v.(type) {
				case float64:
					q.Set(qk, fmt.Sprintf("%d", int64(x)))
				default:
					q.Set(qk, fmt.Sprint(x))
				}
			}
		}
		if (name == "agent_events" || name == "ai_log") && q.Get("n") == "" {
			q.Set("n", "200")
		}
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
	}
	var body any
	if t.body != nil {
		b, err := t.body(s, a)
		if err != nil {
			return nil, true, err
		}
		body = b
	} else if t.method != "GET" && t.method != "DELETE" {
		m := map[string]any{}
		for kk, v := range a {
			if !used[kk] {
				m[kk] = v
			}
		}
		body = m
	}
	timeout := t.timeout
	if timeout == 0 {
		timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	code, out := s.callRoute(ctx, t.method, path, body)
	if code >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(out, &e) == nil && e.Error != "" {
			return nil, true, errors.New(e.Error)
		}
		return nil, true, fmt.Errorf("失败（HTTP %d）：%s", code, strings.TrimSpace(clip(string(out), 300)))
	}
	text := strings.TrimSpace(string(out))
	if t.secret {
		text = maskSecrets(text)
	}
	if text == "" {
		text = "好了"
	}
	return toolText(t.title + "：" + clip(text, 30000)), true, nil
}

type phonesView = struct{ ID, Name, GroupID string }

type phonesBatch = phones.BatchResult

// scopedPhone 解析手机并检查这把钥匙能不能管它。
func (s *Server) scopedPhone(ctx context.Context, k aiKey, arg any) (phonesView, error) {
	p, err := s.resolvePhone(ctx, arg)
	if err != nil {
		return phonesView{}, err
	}
	if !k.canPhone(p.ID, p.GroupID) {
		return phonesView{}, fmt.Errorf("这把钥匙不能操作手机「%s」（权限里没给这台）", p.Name)
	}
	return phonesView{p.ID, p.Name, p.GroupID}, nil
}

// scopedBackup 限了手机范围的钥匙只能删自己范围内手机的备份。
func (s *Server) scopedBackup(k aiKey, bid string) (string, error) {
	if bid == "" {
		return "", errors.New("要给 backup_id")
	}
	if !k.limited() {
		return bid, nil
	}
	bs, err := s.svc.ListBackups()
	if err != nil {
		return "", err
	}
	for _, b := range bs {
		if b.ID == bid {
			if !k.canPhone(b.PhoneID, storeView{s}.group(b.PhoneID)) {
				return "", errors.New("这把钥匙不能动这份备份（不是它能管的手机的）")
			}
			return bid, nil
		}
	}
	return "", fmt.Errorf("找不到备份「%s」", bid)
}

func (s *Server) findAIKey(key string) (string, error) {
	if key == "" {
		return "", errors.New("要指定钥匙（ID 或名字，用 ai_info 看）")
	}
	s.aiMu.RLock()
	defer s.aiMu.RUnlock()
	var hit []string
	for _, k := range s.aiKeys {
		if k.ID == key {
			return k.ID, nil
		}
		if strings.EqualFold(k.Name, key) {
			hit = append(hit, k.ID)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	if len(hit) > 1 {
		return "", fmt.Errorf("有 %d 把钥匙都叫「%s」，请用 ID", len(hit), key)
	}
	return "", fmt.Errorf("找不到钥匙「%s」", key)
}

var secretField = regexp.MustCompile(`"(secret|token)":"([^"]{0,6})[^"]*"`)

// maskSecrets 把 JSON 里的 secret / token 字段打码（只留开头几位）。
func maskSecrets(s string) string {
	return secretField.ReplaceAllString(s, `"$1":"$2…（已打码）"`)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && (s[cut]&0xC0) == 0x80 { // 别切在一个汉字中间
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n……（太长，后面还有 %d 字节没显示）", len(s)-cut)
}

func (s *Server) mcpAdminCustom(ctx context.Context, k aiKey, name string, a map[string]any) (map[string]any, bool, error) {
	switch name {
	case "get_phone_params":
		p, err := s.scopedPhone(ctx, k, a["phone"])
		if err != nil {
			return nil, true, err
		}
		for _, v := range s.svc.List(ctx) {
			if v.ID == p.ID {
				b, _ := json.Marshal(map[string]any{"name": v.Name, "modelId": v.ModelID, "androidVersion": v.AndroidVersion, "gapps": v.Gapps, "fields": v.Fields, "resolved": v.Resolved})
				return toolText(clip(string(b), 30000)), true, nil
			}
		}
		return nil, true, errors.New("找不到这台手机")
	case "set_camera_image":
		p, err := s.scopedPhone(ctx, k, a["phone"])
		if err != nil {
			return nil, true, err
		}
		body, _, err := fetchPublic(ctx, argStr(a, "url"))
		if err != nil {
			return nil, true, err
		}
		defer body.Close()
		if err := s.svc.SetCameraFrame(ctx, p.ID, io.LimitReader(body, 30<<20)); err != nil {
			return nil, true, err
		}
		return toolText(fmt.Sprintf("「%s」的摄像头现在放的是这张图", p.Name)), true, nil
	case "batch_install_apk_url", "batch_push_file_url":
		raw, _ := a["phones"].([]any)
		if len(raw) == 0 {
			return nil, true, errors.New("要给 phones（手机 ID 或名字列表）")
		}
		var ids []string
		names := map[string]string{}
		for _, x := range raw {
			p, err := s.scopedPhone(ctx, k, x)
			if err != nil {
				return nil, true, err
			}
			ids = append(ids, p.ID)
			names[p.ID] = p.Name
		}
		body, fname, err := fetchPublic(ctx, argStr(a, "url"))
		if err != nil {
			return nil, true, err
		}
		defer body.Close()
		var b strings.Builder
		if name == "batch_install_apk_url" {
			if !strings.HasSuffix(strings.ToLower(fname), ".apk") {
				fname += ".apk"
			}
			res, err := s.svc.InstallAPKMany(ctx, ids, fname, body)
			if err != nil {
				return nil, true, err
			}
			writeBatch(&b, res, names)
		} else {
			if n := argStr(a, "name"); n != "" {
				fname = n
			}
			dir := argStr(a, "dir")
			if dir == "" {
				dir = "Download"
			}
			res, err := s.svc.UploadFileMany(ctx, ids, dir, fname, body)
			if err != nil {
				return nil, true, err
			}
			writeBatch(&b, res, names)
		}
		return toolText(b.String()), true, nil
	case "import_model_url":
		body, fname, err := fetchPublic(ctx, argStr(a, "url"))
		if err != nil {
			return nil, true, err
		}
		defer body.Close()
		data, err := io.ReadAll(io.LimitReader(body, 200<<20))
		if err != nil {
			return nil, true, err
		}
		res, err := s.svc.ImportModels(ctx, map[string][]byte{fname: data})
		if err != nil {
			return nil, true, err
		}
		out, _ := json.Marshal(res)
		return toolText("导入结果：" + string(out)), true, nil
	case "system_status":
		var b strings.Builder
		for _, x := range []struct{ label, path string }{
			{"主机", "/api/host"}, {"正面小屏", "/api/oled"}, {"断网冻结", "/api/net-freeze"}, {"自动下沉", "/api/auto-sink"}, {"在线升级", "/api/update"},
		} {
			code, out := s.callRoute(ctx, "GET", x.path, nil)
			fmt.Fprintf(&b, "【%s】", x.label)
			if code >= 400 {
				fmt.Fprintf(&b, "读不到（HTTP %d）\n", code)
				continue
			}
			b.WriteString(clip(maskSecrets(strings.TrimSpace(string(out))), 8000))
			b.WriteString("\n")
		}
		return toolText(b.String()), true, nil
	}
	return nil, false, nil
}

func writeBatch(b *strings.Builder, res []phonesBatch, names map[string]string) {
	ok := 0
	for _, r := range res {
		if r.OK {
			ok++
		}
	}
	fmt.Fprintf(b, "%d 台里成功 %d 台：\n", len(res), ok)
	for _, r := range res {
		if r.OK {
			fmt.Fprintf(b, "- 「%s」成功%s\n", names[r.ID], map[bool]string{true: "（" + r.Path + "）", false: ""}[r.Path != ""])
		} else {
			fmt.Fprintf(b, "- 「%s」失败：%s\n", names[r.ID], r.Error)
		}
	}
}
