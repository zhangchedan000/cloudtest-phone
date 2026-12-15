package phones

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Android 与投屏共用同一个只读 ZIP。只在导入或重载机型库时解析，不在轮询和每次开机时解包。
type PowerArchive struct {
	Width     int         `json:"width"`
	Height    int         `json:"height"`
	FPS       int         `json:"fps"`
	Parts     []powerPart `json:"parts"`
	key, file string
	info      os.FileInfo
}
type powerPart struct {
	Repeat     int          `json:"repeat"`
	Pause      int          `json:"pause"`
	Background string       `json:"background"`
	Frames     []powerImage `json:"frames"`
}
type powerImage struct {
	Offset int64 `json:"offset"`
	Size   int   `json:"size"`
	X      int   `json:"x"`
	Y      int   `json:"y"`
	Width  int   `json:"width"`
	Height int   `json:"height"`
}

var powerName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var powerBackground = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
var powerTrim = regexp.MustCompile(`^([0-9]+)x([0-9]+)\+([0-9]+)\+([0-9]+)$`)

// 相同品牌和硬件型号可以共用已导入的动画；多个版本的文件冲突时不猜。
func powerIdentity(m Model) [2]string {
	brand, _ := m.Values["brand"].(string)
	code, _ := m.Values["model"].(string)
	return [2]string{strings.ToLower(strings.TrimSpace(brand)), strings.ToLower(strings.TrimSpace(code))}
}

func loadPowerFiles(dir string, models []Model) {
	byModel := map[[2]string]map[string]*PowerArchive{}
	cache := map[string]*PowerArchive{}
	for i := range models {
		m := &models[i]
		m.powerMedia = nil
		for _, name := range []string{"bootanimation.zip", "bootanimation-dark.zip", "shutdownanimation.zip"} {
			key, _ := m.PowerFiles[name].(string)
			if key == "" {
				continue
			}
			a, known := cache[key]
			if !known {
				var err error
				a, err = readPowerArchive(dir, key)
				if err != nil {
					log.Printf("机型 %s 的 %s 不可用，使用备用动画：%v", m.ID, name, err)
				}
				cache[key] = a
			}
			if a != nil {
				if m.powerMedia == nil {
					m.powerMedia = map[string]*PowerArchive{}
				}
				m.powerMedia[name] = a
				id := powerIdentity(*m)
				if id[0] == "" || id[1] == "" {
					continue
				}
				if byModel[id] == nil {
					byModel[id] = map[string]*PowerArchive{}
				}
				if prior, found := byModel[id][name]; found && prior != a {
					byModel[id][name] = nil
				} else {
					byModel[id][name] = a
				}
			}
		}
	}
	for i, m := range models {
		for name, a := range byModel[powerIdentity(m)] {
			if a == nil || models[i].powerMedia[name] != nil || m.PowerFiles[name] != nil {
				continue
			}
			if models[i].powerMedia == nil {
				models[i].powerMedia = map[string]*PowerArchive{}
			}
			models[i].powerMedia[name] = a
		}
	}
}

func readPowerArchive(dir, key string) (*PowerArchive, error) {
	invalid := fmt.Errorf("不支持的 Android 动画包")
	if len(key) != 64 {
		return nil, invalid
	}
	if _, err := hex.DecodeString(key); err != nil {
		return nil, invalid
	}
	file := filepath.Join(dir, "power", key+".zip")
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return nil, invalid
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != key {
		return nil, invalid
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 2048 {
		return nil, invalid
	}
	files := map[string]*zip.File{}
	var size uint64
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		size += f.UncompressedSize64
		if !f.Mode().IsRegular() || f.Method != zip.Store || f.Flags&1 != 0 || f.UncompressedSize64 != f.CompressedSize64 || f.UncompressedSize64 > 12<<20 || size > 64<<20 || files[f.Name] != nil || !filepath.IsLocal(f.Name) || path.Clean(f.Name) != f.Name || strings.ContainsAny(f.Name, "\\\x00") {
			return nil, invalid
		}
		files[f.Name] = f
	}
	read := func(f *zip.File, limit uint64) ([]byte, error) {
		if f == nil || f.UncompressedSize64 > limit {
			return nil, invalid
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(r)
	}
	desc, err := read(files["desc.txt"], 65536)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(desc)), "\n")
	a := &PowerArchive{key: key, file: file, info: info}
	if _, err = fmt.Sscanf(lines[0], "%d %d %d", &a.Width, &a.Height, &a.FPS); err != nil || a.Width < 1 || a.Width > 4096 || a.Height < 1 || a.Height > 4096 || a.FPS < 1 || a.FPS > 120 {
		return nil, invalid
	}
	total := 0
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) < 4 || (fields[0] != "p" && fields[0] != "c" && fields[0] != "f") || !powerName.MatchString(fields[3]) || len(a.Parts) >= 64 {
			return nil, invalid
		}
		count, e1 := strconv.Atoi(fields[1])
		pause, e2 := strconv.Atoi(fields[2])
		if e1 != nil || e2 != nil || count < 0 || count > 1000 || pause < 0 || pause > 3600 {
			return nil, invalid
		}
		part := powerPart{Repeat: count, Pause: pause, Background: "#000000"}
		for _, field := range fields[4:] {
			if powerBackground.MatchString(field) {
				part.Background = field
				break
			}
		}
		folder := fields[3]
		var names []string
		var trims []string
		if f := files[folder+"/trim.txt"]; f != nil {
			b, err := read(f, 65536)
			if err != nil {
				return nil, err
			}
			trims = strings.Fields(string(b))
		}
		for name := range files {
			if path.Dir(name) != folder {
				continue
			}
			switch strings.ToLower(path.Ext(name)) {
			case ".png", ".jpg", ".jpeg":
				names = append(names, name)
			default:
				if path.Base(name) != "trim.txt" && path.Base(name) != "audio.wav" {
					return nil, invalid
				}
			}
		}
		total += len(names)
		if len(names) == 0 || total > 2048 || (len(trims) > 0 && len(trims) != len(names)) {
			return nil, invalid
		}
		sort.Strings(names)
		for i, name := range names {
			f := files[name]
			data, err := read(f, 12<<20)
			if err != nil {
				return nil, err
			}
			cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || (format != "png" && format != "jpeg") || cfg.Width > 4096 || cfg.Height > 4096 {
				return nil, invalid
			}
			offset, err := f.DataOffset()
			if err != nil || offset < 0 || offset+int64(len(data)) > info.Size() {
				return nil, invalid
			}
			frame := powerImage{Offset: offset, Size: len(data), Width: a.Width, Height: a.Height}
			if len(trims) > 0 {
				v := powerTrim.FindStringSubmatch(trims[i])
				if v == nil {
					return nil, invalid
				}
				for k, p := range []*int{&frame.Width, &frame.Height, &frame.X, &frame.Y} {
					n, err := strconv.Atoi(v[k+1])
					if err != nil || n > 4096 {
						return nil, invalid
					}
					*p = n
				}
				if frame.Width < 1 || frame.Height < 1 || frame.X+frame.Width > a.Width || frame.Y+frame.Height > a.Height {
					return nil, invalid
				}
			}
			part.Frames = append(part.Frames, frame)
		}
		a.Parts = append(a.Parts, part)
	}
	if total == 0 {
		return nil, invalid
	}
	return a, nil
}

func (a *PowerArchive) available() bool {
	if a == nil {
		return false
	}
	st, err := os.Lstat(a.file)
	return err == nil && os.SameFile(st, a.info) && st.Size() == a.info.Size() && st.ModTime().Equal(a.info.ModTime())
}

// 只允许取这台手机当前机型已校验的动画，URL 参数不参与文件路径拼接。
func (s *Service) OpenPowerArchive(id, key string) (*PowerArchive, *os.File, error) {
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil {
		return nil, nil, err
	}
	if m := s.model(p.ModelID); m != nil {
		for _, a := range m.powerMedia {
			if a.key == key && a.available() {
				f, err := os.Open(a.file)
				return a, f, err
			}
		}
	}
	return nil, nil, os.ErrNotExist
}
