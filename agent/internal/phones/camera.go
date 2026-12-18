package phones

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

// 摄像头参数照真机（踩坑 #152，学魔云腾：它的机型包录了真机摄像头的朝向、焦距、光圈、最大分辨率，
// 有的包干脆是整套 CameraCharacteristics，格式和谷歌模拟摄像头的配置文件一模一样）。
// 镜像补了模拟器的模拟摄像头服务（host/image/add-camera.sh，标签 prism.camera=1），它按
// /vendor/etc/config/emu_camera_{back,front}.json 建摄像头、自己合成画面。开机前按机型生成这两个文件挂上去：
// 以模拟器后摄那份（单个摄像头）为底，改成真机的朝向、焦距、光圈、传感器尺寸、方向、最大分辨率。
// 前摄也用后摄的底（模拟器自带的前摄是三合一的超高像素逻辑摄像头，真机前摄没有这样的）。
// 画面是合成的（模拟器的测试场景），不是真的拍到东西。

// CameraInfo 真机一个摄像头（机型包导入的）。
type CameraInfo struct {
	CameraID       string `json:"cameraId,omitempty"`
	ParentID       string `json:"parentId,omitempty"`
	hasOrientation bool
	Facing         string    `json:"facing"` // back / front
	Width          int       `json:"width"`  // 传感器像素（最大分辨率）
	Height         int       `json:"height"`
	FocalLengths   []float64 `json:"focalLengths,omitempty"`
	Apertures      []float64 `json:"apertures,omitempty"`
	Orientation    int       `json:"orientation,omitempty"`
	PhysicalSize   []float64 `json:"physicalSize,omitempty"` // 毫米
}

// Some front cameras explicitly report a zero-degree rotation.
func (c *CameraInfo) UnmarshalJSON(b []byte) error {
	type plain CameraInfo
	var v struct {
		plain
		Rotation *int `json:"orientation"`
		ID       any  `json:"cameraId"`
		Parent   any  `json:"parentId"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*c = CameraInfo(v.plain)
	if v.ID != nil {
		c.CameraID = fmt.Sprint(v.ID)
	}
	if v.Parent != nil {
		c.ParentID = fmt.Sprint(v.Parent)
	}
	if v.Rotation != nil && (*v.Rotation == 0 || *v.Rotation == 90 || *v.Rotation == 180 || *v.Rotation == 270) {
		c.Orientation = *v.Rotation
		c.hasOrientation = true
	}
	return nil
}

// Preserve an explicit 0° in exported models while leaving unknown angles unset.
func (c CameraInfo) MarshalJSON() ([]byte, error) {
	type plain CameraInfo
	var rotation *int
	if c.hasOrientation || c.Orientation != 0 {
		rotation = &c.Orientation
	}
	return json.Marshal(struct {
		plain
		Rotation *int `json:"orientation,omitempty"`
	}{plain(c), rotation})
}

// 没录摄像头的机型用的一般值（常见 1200 万 / 800 万）
var defaultCameras = map[string]CameraInfo{
	"back":  {Facing: "back", Width: 4000, Height: 3000, FocalLengths: []float64{5.43}, Apertures: []float64{1.8}, Orientation: 90},
	"front": {Facing: "front", Width: 3264, Height: 2448, FocalLengths: []float64{3.05}, Apertures: []float64{2.2}, Orientation: 270},
}

var trailingComma = regexp.MustCompile(`,\s*([\]}])`)

// parseCameraJSON 模拟器的配置文件（末尾多逗号，标准 JSON 解析器不认）。数组的取第一个。
func parseCameraJSON(b []byte) (map[string][]string, error) {
	b = trailingComma.ReplaceAll(b, []byte("$1"))
	var one map[string][]string
	if err := json.Unmarshal(b, &one); err == nil {
		return one, nil
	}
	var many []map[string][]string
	if err := json.Unmarshal(b, &many); err != nil || len(many) == 0 {
		return nil, fmt.Errorf("摄像头配置解析不了：%v", err)
	}
	return many[0], nil
}

func fstr(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// sizeLists 带尺寸的列表：每项几个数（格式, 宽, 高, 第四个）
var sizeLists = []string{"android.scaler.availableStreamConfigurations", "android.scaler.availableMinFrameDurations", "android.scaler.availableStallDurations"}

// cameraConfig 以模拟器后摄为底，换成这个摄像头的参数。
func cameraConfig(base map[string][]string, c CameraInfo) map[string][]string {
	out := map[string][]string{}
	for k, v := range base {
		out[k] = append([]string(nil), v...)
	}
	w, h := c.Width, c.Height
	if c.Facing == "front" {
		out["android.lens.facing"] = []string{"FRONT"}
		out["android.flash.info.available"] = []string{"FALSE"}
	} else {
		out["android.lens.facing"] = []string{"BACK"}
	}
	if len(c.FocalLengths) > 0 {
		out["android.lens.info.availableFocalLengths"] = nil
		for _, f := range c.FocalLengths {
			out["android.lens.info.availableFocalLengths"] = append(out["android.lens.info.availableFocalLengths"], fstr(f))
		}
	}
	if len(c.Apertures) > 0 {
		out["android.lens.info.availableApertures"] = nil
		for _, a := range c.Apertures {
			out["android.lens.info.availableApertures"] = append(out["android.lens.info.availableApertures"], fstr(a))
		}
	}
	if c.hasOrientation || c.Orientation != 0 {
		out["android.sensor.orientation"] = []string{strconv.Itoa(c.Orientation)}
	}
	if w < 640 || h < 480 || w > 12000 || h > 12000 {
		return out
	}
	ws, hs := strconv.Itoa(w), strconv.Itoa(h)
	out["android.sensor.info.pixelArraySize"] = []string{ws, hs}
	out["android.sensor.info.activeArraySize"] = []string{"0", "0", ws, hs}
	out["android.sensor.info.preCorrectionActiveArraySize"] = []string{"0", "0", ws, hs}
	phys := c.PhysicalSize
	if len(phys) != 2 || phys[0] <= 0 {
		phys = []float64{float64(w) * 0.0012, float64(h) * 0.0012} // 1.2µm 像素
	}
	out["android.sensor.info.physicalSize"] = []string{fmt.Sprintf("%.4f", phys[0]), fmt.Sprintf("%.4f", phys[1])}
	out["android.jpeg.maxSize"] = []string{strconv.Itoa(w*h*3/2 + 65536)}
	// 尺寸列表：模拟器原有的分辨率都留着（别的参数引用它们，比如特效模式的最大尺寸，去掉了摄像头建不起来），
	// 加上真机的最大分辨率（JPEG / YUV / 预览三种输出）；超过真机传感器的去掉；RAW（格式 32）只能是整个传感器
	for _, key := range sizeLists {
		v := out[key]
		var nv []string
		have := map[string]bool{}
		for i := 0; i+3 < len(v); i += 4 {
			fw, _ := strconv.Atoi(v[i+1])
			fh, _ := strconv.Atoi(v[i+2])
			rec := []string{v[i], v[i+1], v[i+2], v[i+3]}
			if v[i] == "32" {
				rec[1], rec[2] = ws, hs
			} else if fw > w || fh > h {
				continue
			}
			have[rec[0]+" "+rec[1]+" "+rec[2]] = true
			nv = append(nv, rec...)
		}
		for _, f := range []string{"33", "35", "34"} {
			if have[f+" "+ws+" "+hs] {
				continue
			}
			switch key {
			case "android.scaler.availableStreamConfigurations":
				nv = append(nv, f, ws, hs, "OUTPUT")
			case "android.scaler.availableMinFrameDurations":
				nv = append(nv, f, ws, hs, "33333333")
			default: // 拍照停顿时间只有 JPEG 有：真机约 6.5 纳秒 / 像素
				if f == "33" {
					nv = append(nv, f, ws, hs, strconv.Itoa(int(math.Round(float64(w*h)*6.5))))
				}
			}
		}
		out[key] = nv
	}
	// A scene mode must point at a published processed output size. Small
	// secondary lenses may have lost the emulator's 1856x1392 stream above.
	scene := out["android.control.availableExtendedSceneModeMaxSizes"]
	streams := out["android.scaler.availableStreamConfigurations"]
	for j := 0; j+2 < len(scene); j += 3 {
		if scene[j] == "0" {
			continue
		}
		mw, _ := strconv.Atoi(scene[j+1])
		mh, _ := strconv.Atoi(scene[j+2])
		best, bw, bh := 0, "", ""
		for i := 0; i+3 < len(streams); i += 4 {
			if streams[i] != "35" || streams[i+3] != "OUTPUT" {
				continue
			}
			x, _ := strconv.Atoi(streams[i+1])
			y, _ := strconv.Atoi(streams[i+2])
			if x > 0 && y > 0 && x <= mw && y <= mh && x*y > best {
				best, bw, bh = x*y, streams[i+1], streams[i+2]
			}
		}
		if best > 0 {
			scene[j+1], scene[j+2] = bw, bh
		}
	}
	return out
}

// pickCamera 选择基础前后摄，供原生双摄和扩展初始化使用。
func pickCamera(m *Model, facing string) CameraInfo {
	if m != nil {
		for _, c := range m.Cameras {
			if c.Facing == facing && c.Width > 0 && c.Height > 0 {
				if !c.hasOrientation && c.Orientation == 0 {
					c.Orientation = defaultCameras[facing].Orientation
				}
				return c
			}
		}
	}
	return defaultCameras[facing]
}

// cameraBinds 镜像带模拟摄像头时，开机前挂的前后摄配置。
func (s *Service) cameraBinds(ctx context.Context, id, image string, m *Model) []string {
	if s.imageLabel(ctx, image, "prism.camera") != "1" {
		return nil
	}
	const back = "/vendor/etc/config/emu_camera_back.json"
	mods, err := s.hwModules(ctx, image, map[string]string{"etc/emu_camera_back.json": back})
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(mods["etc/emu_camera_back.json"])
	if err != nil {
		return nil
	}
	base, err := parseCameraJSON(raw)
	if err != nil || len(base["android.sensor.info.pixelArraySize"]) != 2 {
		log.Printf("手机 %s：模拟摄像头的配置认不出，摄像头参数照镜像：%v", id, err)
		return nil
	}
	dir := filepath.Join(s.phoneDir(id), "camera")
	_ = os.MkdirAll(dir, 0o755)
	var binds []string
	for _, facing := range []string{"back", "front"} {
		b, _ := json.MarshalIndent(cameraConfig(base, pickCamera(m, facing)), "", " ")
		p := filepath.Join(dir, "emu_camera_"+facing+".json")
		if os.WriteFile(p, b, 0o644) != nil {
			return nil
		}
		binds = append(binds, p+":/vendor/etc/config/emu_camera_"+facing+".json:ro")
	}
	list := cameraList(base, m)
	if len(list) > 0 && !(len(list) == 2 && list[0]["android.lens.facing"][0] == "BACK" && list[1]["android.lens.facing"][0] == "FRONT") {
		extra, err := s.multiCameraBinds(ctx, image, dir, list)
		if err != nil {
			log.Printf("手机 %s：多摄配置失败，保留基础前后摄：%v", id, err)
		} else {
			binds = append(binds, extra...)
		}
	}
	return binds
}

// The emulator normally publishes only two cameras. Its HWL extension reads
// this list in device order, including separate lenses of the same facing.
func cameraList(base map[string][]string, m *Model) []map[string][]string {
	if m == nil {
		return nil
	}
	var out []map[string][]string
	for _, c := range m.Cameras {
		defaults, ok := defaultCameras[c.Facing]
		if !ok || c.Width <= 0 || c.Height <= 0 {
			continue
		}
		if !c.hasOrientation && c.Orientation == 0 {
			c.Orientation = defaults.Orientation
		}
		out = append(out, cameraConfig(base, c))
	}
	return out
}

// The extension uses the C++ interface of these two AOSP emulator builds.
// Unknown builds retain the stock provider instead of risking an ABI mismatch.
func compatibleCameraHWL(data []byte) bool {
	switch fmt.Sprintf("%x", sha256.Sum256(data)) {
	case "6ba48b23e97c4a9b10b22f4a873f4f9da3297f27d36770158f16d9eebb436991",
		"e9566298975e3346c5c5a797f0a96bf48f5901b2391fae4b56b58e9befb8cb83":
		return true
	}
	return false
}

const cameraHWL = "/vendor/lib64/libgooglecamerahwl_impl.so"

func (s *Service) multiCameraBinds(ctx context.Context, image, dir string, list []map[string][]string) ([]string, error) {
	if len(list) > 32 {
		return nil, fmt.Errorf("镜头数量 %d 超过上限 32", len(list))
	}
	if s.cfg.Tools == nil {
		return nil, fmt.Errorf("管家没有相机模块")
	}
	module, err := fs.ReadFile(s.cfg.Tools, "libprism_camera.so")
	if err != nil {
		return nil, err
	}
	mods, err := s.hwModules(ctx, image, map[string]string{"lib64/libgooglecamerahwl_impl": cameraHWL})
	if err != nil {
		return nil, err
	}
	backend, err := os.ReadFile(mods["lib64/libgooglecamerahwl_impl"])
	if err != nil {
		return nil, err
	}
	if !compatibleCameraHWL(backend) {
		return nil, fmt.Errorf("未验证的相机模块版本")
	}
	conf, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	var binds []string
	for _, part := range []struct {
		name, path string
		data       []byte
	}{
		{"prism_cameras.json", "/vendor/etc/config/prism_cameras.json", conf},
		{"libprism_camera_base.so", "/vendor/lib64/libprism_camera_base.so", backend},
		{"libprism_camera.so", cameraHWL, module},
	} {
		p := filepath.Join(dir, part.name)
		if err := os.WriteFile(p, part.data, 0644); err != nil {
			return nil, err
		}
		binds = append(binds, p+":"+part.path+":ro")
	}
	return binds, nil
}
