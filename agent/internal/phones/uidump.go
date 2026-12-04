package phones

// 读屏幕元素（给 AI 控制用，2026-12-04 用户要求）：用安卓自带的 uiautomator dump 把当前界面的控件树导出来，
// 只留 AI 用得上的（有文字 / 描述 / 能点 / 能滚 / 能输入 / 能勾选的），带上位置。
// AI 拿到「写着『登录』的按钮在 (540,1800)」就能点准，不用只靠看截图估坐标。
// 实测（Q1，A14/A15）：一次约 2 秒。uiautomator 是 app_process 程序，环境变量和挂载视图的坑同 apps.go（踩坑 #171）。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const uiWrapper = `for f in /init.environ.rc /data/system/environ/classpath; do
  while read -r k n v; do [ "$k" = export ] && export "$n=$v"; done < "$f"
done
NS=
command -v nsenter >/dev/null 2>&1 && NS="nsenter --mount=/proc/1/ns/mnt --"
out=/data/local/tmp/pp-ui-$$.xml
$NS uiautomator dump "$out" >/dev/null 2>&1
cat "$out" 2>/dev/null
rm -f "$out"
`

// UIElement 屏幕上的一个控件（坐标是手机屏幕像素）。
type UIElement struct {
	Text       string `json:"text,omitempty"`
	Desc       string `json:"desc,omitempty"`  // content-desc（图标按钮常只有这个）
	ResID      string `json:"resId,omitempty"` // 资源名（去掉包名前缀）
	Class      string `json:"class"`           // 控件类型短名：Button / TextView / EditText …
	Package    string `json:"package,omitempty"`
	Clickable  bool   `json:"clickable,omitempty"`
	LongClick  bool   `json:"longClickable,omitempty"`
	Scrollable bool   `json:"scrollable,omitempty"`
	Editable   bool   `json:"editable,omitempty"`
	Checkable  bool   `json:"checkable,omitempty"`
	Checked    bool   `json:"checked,omitempty"`
	Focused    bool   `json:"focused,omitempty"`
	Selected   bool   `json:"selected,omitempty"`
	Disabled   bool   `json:"disabled,omitempty"`
	Password   bool   `json:"password,omitempty"`
	Bounds     [4]int `json:"bounds"` // 左 上 右 下
}

// Center 控件中心点。
func (e UIElement) Center() (int, int) {
	return (e.Bounds[0] + e.Bounds[2]) / 2, (e.Bounds[1] + e.Bounds[3]) / 2
}

// UIScreen 一次读到的界面。
type UIScreen struct {
	Package  string      `json:"package"` // 当前前台 App 的包名
	Width    int         `json:"width"`
	Height   int         `json:"height"`
	Rotation int         `json:"rotation"`
	Elements []UIElement `json:"elements"`
}

type uiNode struct {
	Text       string   `xml:"text,attr"`
	ResID      string   `xml:"resource-id,attr"`
	Class      string   `xml:"class,attr"`
	Package    string   `xml:"package,attr"`
	Desc       string   `xml:"content-desc,attr"`
	Checkable  string   `xml:"checkable,attr"`
	Checked    string   `xml:"checked,attr"`
	Clickable  string   `xml:"clickable,attr"`
	Enabled    string   `xml:"enabled,attr"`
	Focusable  string   `xml:"focusable,attr"`
	Focused    string   `xml:"focused,attr"`
	Scrollable string   `xml:"scrollable,attr"`
	LongClick  string   `xml:"long-clickable,attr"`
	Password   string   `xml:"password,attr"`
	Selected   string   `xml:"selected,attr"`
	Bounds     string   `xml:"bounds,attr"`
	Children   []uiNode `xml:"node"`
}

type uiHierarchy struct {
	Rotation int      `xml:"rotation,attr"`
	Nodes    []uiNode `xml:"node"`
}

var boundsRe = regexp.MustCompile(`^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$`)

// 同一台手机同时只跑一个 dump（uiautomator 同时跑两个会互相打断）。
var uiLocks sync.Map // id -> *sync.Mutex

func uiPath() string {
	sum := sha256.Sum256([]byte(uiWrapper))
	return "/data/local/tmp/pp-ui-" + hex.EncodeToString(sum[:4]) + ".sh"
}

// ensureUITool 脚本不在手机里就放进去（重置会清空 /data/local/tmp）。
func (s *Service) ensureUITool(ctx context.Context, name string) (string, error) {
	sh := uiPath()
	if _, err := s.run.Run(ctx, "docker", "exec", name, "test", "-f", sh); err == nil {
		return sh, nil
	}
	dir := filepath.Join(s.cfg.DataDir, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "ui-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, werr := f.WriteString(uiWrapper)
	_ = f.Close()
	if werr != nil {
		return "", werr
	}
	if out, err := s.run.Run(ctx, "docker", "cp", f.Name(), name+":"+sh); err != nil {
		return "", fmt.Errorf("放读屏脚本：%v %s", err, out)
	}
	return sh, nil
}

// UIElements 读当前界面的控件（只留有用的）。
func (s *Service) UIElements(ctx context.Context, id string) (UIScreen, error) {
	if err := s.requireRunning(ctx, id, true); err != nil {
		return UIScreen{}, err
	}
	mu, _ := uiLocks.LoadOrStore(id, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	name := containerName(id)
	sh, err := s.ensureUITool(ctx, name)
	if err != nil {
		return UIScreen{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := s.run.Run(ctx, "docker", "exec", name, "sh", sh)
	if err != nil {
		return UIScreen{}, fmt.Errorf("读屏幕元素失败：%v %s", err, lastLine(out))
	}
	return parseUIDump(out)
}

// parseUIDump 解析 uiautomator 的 XML（输出前后可能夹着别的行）。
func parseUIDump(out string) (UIScreen, error) {
	i := strings.Index(out, "<hierarchy")
	j := strings.LastIndex(out, "</hierarchy>")
	if i < 0 || j < i {
		return UIScreen{}, fmt.Errorf("读屏幕元素失败：没拿到界面（可能正在切换画面或是安全页面，稍后再试）")
	}
	var h uiHierarchy
	if err := xml.Unmarshal([]byte(out[i:j+len("</hierarchy>")]), &h); err != nil {
		return UIScreen{}, fmt.Errorf("读屏幕元素失败：%v", err)
	}
	scr := UIScreen{Rotation: h.Rotation}
	var walk func(n uiNode)
	walk = func(n uiNode) {
		b, ok := parseBounds(n.Bounds)
		if ok {
			if b[2] > scr.Width {
				scr.Width = b[2]
			}
			if b[3] > scr.Height {
				scr.Height = b[3]
			}
		}
		if scr.Package == "" && n.Package != "" {
			scr.Package = n.Package
		}
		cls := n.Class
		if k := strings.LastIndex(cls, "."); k >= 0 {
			cls = cls[k+1:]
		}
		e := UIElement{
			Text: strings.TrimSpace(n.Text), Desc: strings.TrimSpace(n.Desc), Class: cls, Package: n.Package,
			Clickable: n.Clickable == "true", LongClick: n.LongClick == "true", Scrollable: n.Scrollable == "true",
			Editable:  strings.Contains(n.Class, "EditText") || (n.Focusable == "true" && strings.Contains(strings.ToLower(n.Class), "edit")),
			Checkable: n.Checkable == "true", Checked: n.Checked == "true", Focused: n.Focused == "true",
			Selected: n.Selected == "true", Disabled: n.Enabled == "false", Password: n.Password == "true", Bounds: b,
		}
		if k := strings.Index(n.ResID, ":id/"); k >= 0 {
			e.ResID = n.ResID[k+4:]
		} else {
			e.ResID = n.ResID
		}
		useful := e.Text != "" || e.Desc != "" || e.Clickable || e.LongClick || e.Scrollable || e.Editable || e.Checkable
		if ok && useful && b[2] > b[0] && b[3] > b[1] {
			scr.Elements = append(scr.Elements, e)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	for _, n := range h.Nodes {
		walk(n)
	}
	return scr, nil
}

func parseBounds(s string) ([4]int, bool) {
	m := boundsRe.FindStringSubmatch(s)
	if m == nil {
		return [4]int{}, false
	}
	var b [4]int
	for k := 0; k < 4; k++ {
		b[k], _ = strconv.Atoi(m[k+1])
	}
	return b, true
}
