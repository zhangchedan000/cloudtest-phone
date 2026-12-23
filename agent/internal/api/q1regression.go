package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

var jobsMu sync.Mutex
var active bool

func (s *Server) r6dir() string { return filepath.Join(s.svc.Config().DataDir, "q1-regression") }
func (s *Server) launchR6(mode string) error {
	jobsMu.Lock()
	defer jobsMu.Unlock()
	if active {
		return fmt.Errorf("有任务正在执行")
	}
	cfg := s.svc.Config()
	absent15, absent16 := cfg.GappsImages[15] == "", cfg.GappsImages[16] == ""
	needPair := mode != "quick" && mode != "recover"
	if cfg.DataDir != "/mmc/pp-data" || (needPair && (absent15 || absent16)) || (mode == "quick" && absent15 && absent16) || cfg.Tools == nil || s.token == "" {
		return fmt.Errorf("此功能仅适用于 Q1 双商店版环境")
	}
	if mode != "recover" && mode != "startup" && mode != "standard" && mode != "full" && mode != "quick" && mode != "six" && mode != "newest" {
		return fmt.Errorf("未知的验收模式")
	}
	if !s.svc.BeginMaintenance() {
		return fmt.Errorf("有升级、备份或恢复任务正在执行")
	}
	transferred := false
	defer func() {
		if !transferred {
			s.svc.EndMaintenance()
		}
	}()
	code, e := fs.ReadFile(cfg.Tools, "q1-runner.py")
	if e != nil {
		return e
	}
	if mode == "full" || mode == "newest" {
		probe, err := fs.ReadFile(cfg.Tools, "web_qa.py")
		if err != nil {
			return err
		}
		watch, err := fs.ReadFile(cfg.Tools, "gpu_watch.py")
		if err != nil {
			return err
		}
		matrix, err := fs.ReadFile(cfg.Tools, "presentation.js")
		if err != nil {
			return err
		}
		probe = bytes.Replace(probe, []byte("/*Q1_PRESENTATION*/"), matrix, 1)
		code = bytes.Join([][]byte{watch, probe, code}, []byte("\n"))
	}
	dir := s.r6dir()
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	if mode == "standard" || mode == "full" || mode == "newest" {
		for _, name := range []string{"q1check.apk", "chart.apk", "q1-gles-arm64"} {
			data, err := fs.ReadFile(cfg.Tools, name)
			if err != nil {
				return err
			}
			dest := filepath.Join(dir, name)
			if e = os.WriteFile(dest+".new", data, 0600); e != nil {
				return e
			}
			if e = os.Rename(dest+".new", dest); e != nil {
				return e
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	cmd := exec.CommandContext(ctx, "python3", "-I", "-B", "-c", string(code), mode, s.version, cfg.GappsImages[15], cfg.GappsImages[16])
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "PP_TOKEN=" + s.token, "PYTHONUTF8=1"}
	if e = cmd.Start(); e != nil {
		cancel()
		return e
	}
	transferred = true
	active = true
	go func() {
		defer cancel()
		err := cmd.Wait()
		jobsMu.Lock()
		defer jobsMu.Unlock()
		s.svc.EndMaintenance()
		active = false
		if err != nil {
			b, _ := json.Marshal(map[string]any{"state": "interrupted", "mode": mode, "phase": "任务中断，请检查临时实例与历史结果", "errors": []string{"执行器异常或超时"}})
			os.WriteFile(filepath.Join(dir, "interrupted.json"), b, 0600)
		} else {
			_ = os.Remove(filepath.Join(dir, "interrupted.json"))
		}
	}()
	return nil
}
func (s *Server) RecoverRegression() {
	if _, err := os.Stat(filepath.Join(s.r6dir(), "latest.json")); err == nil {
		_ = s.launchR6("recover")
	}
}
func (s *Server) storeRegression(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.token == "" || !s.tokenOK(r) {
		writeErr(w, 403, "需要管家权限")
		return
	}
	if r.Method == "POST" {
		var b struct {
			Mode string `json:"mode"`
		}
		if decode(r, &b) != nil || (b.Mode != "quick" && b.Mode != "startup" && b.Mode != "standard" && b.Mode != "full" && b.Mode != "six" && b.Mode != "newest") {
			writeErr(w, 400, "验收模式无效")
			return
		}
		if e := s.launchR6(b.Mode); e != nil {
			writeErr(w, 409, e.Error())
			return
		}
		writeJSON(w, 202, map[string]any{"state": "running", "phase": "任务启动中", "mode": b.Mode})
		return
	}
	jobsMu.Lock()
	busy := active
	jobsMu.Unlock()
	var status map[string]any
	for _, name := range []string{"interrupted.json", "latest.json"} {
		raw, err := os.ReadFile(filepath.Join(s.r6dir(), name))
		if err == nil && json.Unmarshal(raw, &status) == nil {
			break
		}
	}
	if status == nil {
		status = map[string]any{"state": "idle", "phase": "暂无运行记录"}
	}
	if busy && status["state"] != "running" {
		status = map[string]any{"state": "running", "phase": "正在核对任务状态"}
	} else if !busy && status["state"] == "running" {
		status["state"] = "interrupted"
	}
	status["agentVersion"] = s.version
	if v, ok := status["version"].(string); ok {
		status["historical"] = v != s.version
	}
	writeJSON(w, 200, status)
}
