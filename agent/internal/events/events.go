// Package events 是管理页「日志」页的数据源（2026-12-11 用户要求：单独一个日志页、分几类，方便排查问题）。
//
// 两路来源：
//   - 管家自己打的运行日志（log.Printf）：CaptureStdLog 接管标准 log，按打日志的源文件归类（网络 / 手机 / 系统…），
//     按关键字判断级别（失败 → 错误，不通 / 重试 → 提醒）。原来输出到 stderr（OpenRC / journal）照旧。
//   - 管理页的改动操作（开关机、新建、删除、换代理…）：api 包的中间件调 Add 记一条「操作记录」。
//
// 存法：内存里留最近 Max 条，同时追加写到 数据目录/events.log（JSON 一行一条），超过 4MB 滚到 .1；
// 管家重启时从文件读回，所以重启前的日志还在。
package events

import (
	"bufio"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 类别（管理页按这个分标签）。AI 操作单独有日志（api/aisettings.go），管理页自己拼进来。
const (
	CatOp     = "op"     // 管理页上做的操作
	CatPhone  = "phone"  // 手机开关机、开机设置、备份、传感器等
	CatNet    = "net"    // 网络、代理、WiFi、断网待机
	CatSystem = "system" // 管家程序、升级、宿主机、镜像
)

// 级别。
const (
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
)

// Event 一条日志。
type Event struct {
	Time     time.Time `json:"time"`
	Cat      string    `json:"cat"`
	Level    string    `json:"level"`
	Msg      string    `json:"msg"`
	Phone    string    `json:"phone,omitempty"` // 涉及的手机 ID
	Run      string    `json:"run,omitempty"`
	Revision string    `json:"revision,omitempty"`
	Action   string    `json:"action,omitempty"`
	Result   string    `json:"result,omitempty"`
	Src      string    `json:"src,omitempty"` // 运行日志：哪个源文件打的（排查用）
	IP       string    `json:"ip,omitempty"`  // 操作记录：从哪台电脑点的
}

// Max 内存里最多留多少条。
const Max = 5000

const maxFile = 4 << 20

// Log 一个日志本（一般只用 Default）。
type Log struct {
	mu   sync.Mutex
	buf  []Event
	path string
	f    *os.File
	size int64
}

// Default 全局日志本：Open 之前只记内存。
var Default = &Log{}

// Open 打开 dir/events.log：读回上次的记录，之后的追加写进去。
func (l *Log) Open(dir string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.path = filepath.Join(dir, "events.log")
	old := append(readFile(l.path+".1"), readFile(l.path)...)
	// 读回的放前面，Open 之前内存里已经记下的（启动早期）接在后面
	l.buf = append(old, l.buf...)
	if len(l.buf) > Max {
		l.buf = l.buf[len(l.buf)-Max:]
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, _ := f.Stat()
	l.f = f
	if st != nil {
		l.size = st.Size()
	}
	return nil
}

func readFile(path string) []Event {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil && !e.Time.IsZero() {
			out = append(out, e)
		}
	}
	return out
}

// Add 记一条。
func (l *Log) Add(e Event) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	if e.Level == "" {
		e.Level = LevelInfo
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, e)
	if len(l.buf) > Max+Max/10 { // 攒一点再裁，免得每条都挪数组
		l.buf = append([]Event(nil), l.buf[len(l.buf)-Max:]...)
	}
	if l.f == nil {
		return
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	b = append(b, '\n')
	if l.size+int64(len(b)) > maxFile {
		l.f.Close()
		_ = os.Rename(l.path, l.path+".1")
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			l.f = nil
			return
		}
		l.f, l.size = f, 0
	}
	n, _ := l.f.Write(b)
	l.size += int64(n)
}

// Query 新的在前，最多 n 条；cat / level 为空表示不筛。
func (l *Log) Query(n int, cat, level string) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Event{}
	for i := len(l.buf) - 1; i >= 0 && len(out) < n; i-- {
		e := l.buf[i]
		if (cat == "" || e.Cat == cat) && (level == "" || e.Level == level) {
			out = append(out, e)
		}
	}
	return out
}

// Counts 每个类别多少条、其中错误多少条（管理页标签上的数字）。
func (l *Log) Counts() map[string][2]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := map[string][2]int{}
	for _, e := range l.buf {
		c := m[e.Cat]
		c[0]++
		if e.Level == LevelError {
			c[1]++
		}
		m[e.Cat] = c
	}
	return m
}

// Clear 清空（内存和文件）。
func (l *Log) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = nil
	if l.f != nil {
		_ = l.f.Truncate(0)
		l.size = 0
	}
	if l.path != "" {
		_ = os.Remove(l.path + ".1")
	}
}

// Add 记到 Default。
func Add(e Event) { Default.Add(e) }

// CaptureStdLog 接管标准 log：照旧写到 out（一般是 stderr），同时每行记一条运行日志。
func CaptureStdLog(out io.Writer) {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	log.SetOutput(io.MultiWriter(out, stdWriter{}))
}

type stdWriter struct{}

// 「2026/12/11 12:00:00 netfreeze.go:88: 内容」
var stdLine = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} ([\w.-]+\.go):\d+: (.*)$`)

func (stdWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		src, msg := "", line
		if m := stdLine.FindStringSubmatch(line); m != nil {
			src, msg = m[1], m[2]
		}
		Add(runtimeEvent(src, msg))
	}
	return len(p), nil
}

// CatOf 按打日志的源文件归类。
func CatOf(src string) string {
	f := strings.TrimSuffix(src, ".go")
	switch {
	case f == "":
		return CatSystem
	case strings.Contains(f, "net") || strings.Contains(f, "wifi") || strings.Contains(f, "proxy") ||
		strings.Contains(f, "router") || strings.Contains(f, "health") || strings.Contains(f, "mihomo") ||
		strings.Contains(f, "dns") || strings.Contains(f, "tunnel") || strings.Contains(f, "sub"):
		return CatNet
	case strings.Contains(f, "update") || strings.Contains(f, "hostguard") || strings.Contains(f, "main") ||
		strings.Contains(f, "selfcheck") || strings.Contains(f, "tls") || strings.Contains(f, "image") ||
		strings.Contains(f, "autoreboot") || strings.Contains(f, "tiering") || strings.Contains(f, "api") ||
		strings.Contains(f, "mcp") || strings.Contains(f, "static") || strings.Contains(f, "store"):
		return CatSystem
	default:
		return CatPhone
	}
}

var (
	errWords  = []string{"失败", "错误", "出错", "崩", "panic", "fatal", "error", "failed", "cannot", "can't"}
	warnWords = []string{"不通", "重试", "超时", "警告", "跳过", "没能", "不可用", "退回", "warn", "timeout", "retry"}
)

// LevelOf 按关键字判断级别。
func LevelOf(msg string) string {
	low := strings.ToLower(msg)
	for _, w := range errWords {
		if strings.Contains(low, w) {
			return LevelError
		}
	}
	for _, w := range warnWords {
		if strings.Contains(low, w) {
			return LevelWarn
		}
	}
	return LevelInfo
}

func runtimeEvent(src, msg string) Event {
	e := Event{Cat: CatOf(src), Level: LevelOf(msg), Msg: msg, Src: src}
	if src != "gmsfreeze.go" {
		return e
	}
	e.Cat = CatNet
	fields := strings.Fields(msg)
	if len(fields) < 2 {
		return e
	}
	if len(fields) >= 3 && strings.HasPrefix(msg, "GMS network ") {
		e.Phone = fields[2]
		for _, f := range fields[3:] {
			k, v, _ := strings.Cut(f, "=")
			switch k {
			case "run":
				e.Run = v
			case "revision":
				e.Revision = v
			case "node":
				e.Action = "probe"
				e.Result = v
				e.Level = LevelInfo
			}
		}
		if strings.Contains(msg, " pause failed:") {
			e.Action = "pause"
			e.Result = "failed"
			e.Level = LevelError
		}
		if strings.Contains(msg, " resume pending:") {
			e.Action = "resume"
			e.Result = "pending"
			e.Level = LevelWarn
		}
	} else if strings.HasPrefix(msg, "断网自动待机：") {
		e.Phone = strings.TrimPrefix(fields[0], "断网自动待机：")
		if strings.Contains(msg, "已待机") {
			e.Action = "pause"
			e.Result = "done"
			e.Level = LevelInfo
		}
		if strings.Contains(msg, "已恢复") {
			e.Action = "resume"
			e.Result = "done"
			e.Level = LevelInfo
		}
	}
	return e
}
