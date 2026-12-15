package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/zhangchedan000/prism-phone/agent/internal/events"
)

// 「日志」页（2026-12-11）：管理页上做的改动记成「操作记录」，和管家运行日志一起由 GET /api/events 给出。

// opNames 改动类接口 → 日志里显示的说法。不在表里的不记（打字、点屏幕、麦克风、剪贴板这类太频繁 / 涉及隐私）。
var opNames = map[string]string{
	"PUT /api/host":                        "改本机名字",
	"POST /api/models/reload":              "重新加载机型库",
	"POST /api/models/import":              "导入机型",
	"POST /api/phones":                     "新建云机",
	"PUT /api/phones/{id}":                 "改参数",
	"DELETE /api/phones/{id}":              "删除",
	"POST /api/phones/{id}/start":          "开机",
	"POST /api/phones/{id}/restart":        "重启",
	"POST /api/phones/{id}/stop":           "关机",
	"POST /api/phones/{id}/suspend":        "待机",
	"POST /api/phones/{id}/resume":         "从待机恢复",
	"POST /api/phones/{id}/hibernate":      "休眠",
	"POST /api/phones/{id}/pin":            "锁定 / 解锁待机",
	"POST /api/auto-sink":                  "改「内存满自动转休眠」",
	"POST /api/net-freeze":                 "改「断网自动待机」",
	"POST /api/phones/{id}/reset":          "一键重置 / 刷机",
	"POST /api/phones/{id}/renew":          "一键新机",
	"POST /api/phones/{id}/proxy":          "换代理",
	"POST /api/phones/{id}/import-params":  "导入真机参数",
	"POST /api/phones/{id}/apps":           "打开 / 卸载应用",
	"POST /api/phones/{id}/location":       "设虚拟定位",
	"DELETE /api/phones/{id}/location":     "关虚拟定位",
	"POST /api/phones/{id}/sms":            "发短信给手机",
	"POST /api/phones/{id}/shake":          "摇一摇",
	"POST /api/phones/{id}/adb-key":        "授权 ADB",
	"POST /api/phones/{id}/apk":            "装 APK",
	"POST /api/phones/{id}/files":          "上传文件",
	"POST /api/phones/{id}/camera-frame":   "设摄像头画面",
	"DELETE /api/phones/{id}/camera-frame": "清摄像头画面",
	"POST /api/batch/apk":                  "批量装 APK",
	"POST /api/batch/files":                "批量传文件",
	"POST /api/proxies":                    "添加代理",
	"PUT /api/proxies/{id}":                "改代理",
	"DELETE /api/proxies/{id}":             "删除代理",
	"POST /api/proxies/{id}/check":         "检测代理",
	"POST /api/proxies/import":             "批量导入代理",
	"POST /api/proxies/{id}/refresh":       "更新订阅",
	"POST /api/phones/{id}/backup":         "备份",
	"POST /api/phones/{id}/restore":        "从备份恢复",
	"DELETE /api/backups/{bid}":            "删除备份",
	"DELETE /api/trash/{name}":             "清理回收站",
	"POST /api/servers":                    "添加服务器",
	"PUT /api/servers/{id}":                "改服务器",
	"DELETE /api/servers/{id}":             "去掉服务器",
	"POST /api/update":                     "在线升级管家",
	"POST /api/oled":                       "开关正面小屏",
	"POST /api/groups":                     "新建分组",
	"PUT /api/groups/{id}":                 "改分组",
	"DELETE /api/groups/{id}":              "删除分组",
	"PUT /api/ai":                          "开关 AI 控制",
	"POST /api/ai/keys":                    "新建 AI 钥匙",
	"PUT /api/ai/keys/{id}":                "改 AI 钥匙",
	"DELETE /api/ai/keys/{id}":             "删除 AI 钥匙",
	"POST /api/ai/keys/{id}/rotate":        "换 AI 钥匙口令",
	"POST /api/ai/tunnel":                  "开关 AI 外网入口",
	"DELETE /api/ai/log":                   "清空 AI 操作记录",
	"DELETE /api/events":                   "清空日志",
}

// opRecorder 记下状态码和出错时的说明（{"error": "..."}）。
type opRecorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (r *opRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *opRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.status >= 400 && r.body.Len() < 1024 {
		r.body.Write(b)
	}
	return r.ResponseWriter.Write(b)
}

func (r *opRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// logOps 包住 mux：改动类请求处理完记一条「操作记录」。
func (s *Server) logOps(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodOptions || r.Method == http.MethodHead || !strings.HasPrefix(r.URL.Path, "/api/") {
			mux.ServeHTTP(w, r)
			return
		}
		_, pattern := mux.Handler(r)
		what, ok := opNames[pattern]
		if !ok {
			mux.ServeHTTP(w, r)
			return
		}
		rec := &opRecorder{ResponseWriter: w}
		mux.ServeHTTP(rec, r)
		id := r.PathValue("id")
		e := events.Event{Cat: events.CatOp, Level: events.LevelInfo, IP: clientIP(r)}
		if strings.HasPrefix(pattern, "POST /api/phones/{id}") || strings.HasPrefix(pattern, "PUT /api/phones/{id}") || strings.HasPrefix(pattern, "DELETE /api/phones/{id}") {
			e.Phone = id
			what = s.phoneLabel(id) + "：" + what
		}
		e.Msg = what
		if rec.status >= 400 {
			e.Level = events.LevelError
			var body struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(rec.body.Bytes(), &body) == nil && body.Error != "" {
				e.Msg += "，失败：" + body.Error
			} else {
				e.Msg += "，失败（" + strconv.Itoa(rec.status) + "）"
			}
		}
		events.Add(e)
	})
}

// phoneLabel 手机名字（删掉的就用 ID）。
func (s *Server) phoneLabel(id string) string {
	if s.store != nil {
		for _, p := range s.store.Snapshot().Phones {
			if p.ID == id {
				return p.Name
			}
		}
	}
	return id
}

// GET /api/events?n=500&cat=net&level=error 最近的日志，新的在前；同时给每类的条数。
func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n, _ := strconv.Atoi(q.Get("n"))
	if n <= 0 || n > events.Max {
		n = 500
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events": events.Default.Query(n, q.Get("cat"), q.Get("level")),
		"counts": events.Default.Counts(),
	})
}

// DELETE /api/events 清空。
func (s *Server) clearEvents(w http.ResponseWriter, _ *http.Request) {
	events.Default.Clear()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
