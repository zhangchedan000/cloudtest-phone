package phones

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ImportResult 导入机型包的结果（给管理页）。
type ImportResult struct {
	Items   json.RawMessage `json:"items,omitempty"`
	Output  []string        `json:"output"` // 导入脚本每个包一行：✓ 一致档 / · 伪装档 / ✗ 失败原因
	Builtin int             `json:"builtin"`
	Local   int             `json:"local"`
}

var safePkgName = regexp.MustCompile(`[^\w.() +-]+`)

var modelPublish sync.Mutex

// ImportModels 导入机型包（我们采集的 / 魔云腾的 zip）到本地机型库，然后重新加载机型库。
// 脚本打包在管家程序里（cfg.Tools：import-model.py、extract-buildprops.py），由板子上的 python3 跑。
func (s *Service) ImportModels(ctx context.Context, pkgs map[string][]byte) (ImportResult, error) {
	return s.ImportModelsMode(ctx, pkgs, "")
}
func (s *Service) ImportModelsMode(ctx context.Context, pkgs map[string][]byte, mode string) (ImportResult, error) {
	modelPublish.Lock()
	defer modelPublish.Unlock()
	if s.cfg.Tools == nil {
		return ImportResult{}, fmt.Errorf("%w：这个管家没带导入脚本", ErrInvalid)
	}
	if _, err := exec.LookPath("python3"); err != nil {
		return ImportResult{}, fmt.Errorf("%w：机器上没有 python3（apk add python3）", ErrInvalid)
	}
	tmp, err := os.MkdirTemp("", "pp-import-")
	if err != nil {
		return ImportResult{}, err
	}
	defer os.RemoveAll(tmp)
	for _, name := range []string{"import-model.py", "extract-buildprops.py"} {
		b, err := fs.ReadFile(s.cfg.Tools, name)
		if err != nil {
			return ImportResult{}, fmt.Errorf("管家里缺导入脚本 %s：%w", name, err)
		}
		if err := os.WriteFile(filepath.Join(tmp, name), b, 0o644); err != nil {
			return ImportResult{}, err
		}
	}
	args := []string{"-I", filepath.Join(tmp, "import-model.py"), "--out", s.LocalModelsDir(),
		"--host-gpu", s.cfg.GPUFamily, "--host-cpus", strconv.Itoa(s.hostCPUs())}
	pkgDir := filepath.Join(tmp, "pkgs")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		return ImportResult{}, err
	}
	resultPath := filepath.Join(tmp, "result.json")
	args = append(args, "--result-json", resultPath)
	if mode == "preview" {
		args = append(args, "--dry-run")
	}
	if mode == "replace" {
		args = append(args, "--replace")
	}
	protected := map[string]bool{}
	for _, ph := range s.store.Snapshot().Phones {
		if managed(ph) {
			protected[ph.ModelID] = true
		}
	}
	for mid := range protected {
		args = append(args, "--protected="+mid)
	}
	names := make([]string, 0, len(pkgs))
	for name := range pkgs {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		data := pkgs[name]
		base := safePkgName.ReplaceAllString(filepath.Base(name), "_")
		// zip = 完整机型包（严格解析）；单文件 json / build.prop 转储 = 兜底导入（import-model.py 自动按 loose 处理，缺字段补板子默认）。
		okExt := false
		for _, e := range []string{".zip", ".json", ".prop", ".properties", ".txt", ".getprop", ".log"} {
			if strings.HasSuffix(strings.ToLower(base), e) {
				okExt = true
				break
			}
		}
		if !okExt {
			return ImportResult{}, fmt.Errorf("%w：%s 认不出格式（支持 .zip 机型包，或单个 device_info.json / 机型档 .json / build.prop 转储）", ErrInvalid, name)
		}
		dir := filepath.Join(pkgDir, strconv.Itoa(i))
		if err := os.Mkdir(dir, 0700); err != nil {
			return ImportResult{}, err
		}
		p := filepath.Join(dir, base)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return ImportResult{}, err
		}
		args = append(args, p)
	}
	if err := os.MkdirAll(s.LocalModelsDir(), 0o755); err != nil {
		return ImportResult{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(cctx, "python3", args...).CombinedOutput()
	res := ImportResult{}
	if b, e := os.ReadFile(resultPath); e == nil && json.Valid(b) {
		res.Items = b
	}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			res.Output = append(res.Output, l)
		}
	}
	if err != nil {
		return res, fmt.Errorf("导入脚本出错：%v（%s）", err, strings.Join(res.Output, "；"))
	}
	if mode != "preview" {
		res.Builtin, res.Local = s.ReloadModels()
	}
	return res, nil
}
