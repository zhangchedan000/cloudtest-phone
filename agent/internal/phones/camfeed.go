package phones

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"io"
	"os"
	"path/filepath"
	"time"

	// 支持的上传图片格式（side-effect 注册解码器）：jpeg / png / gif。
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

// 摄像头喂帧（踩坑 #231）：管家把用户在管理页上传的图片转成 camfeed 注入器认的帧文件
// frame.ppcf，写进手机的 /data/vendor/pp_camfeed/frame.ppcf。camfeed 注入器（host/camfeed/）
// 读到这个文件就让摄像头预览/拍照显示这张图；删掉文件就回默认合成场景（兜底安全）。
//
// 关键点：
//   - /data 是外挂盘（重启、重建都在），所以写一次长期有效，不用开机脚本重放。
//   - 必须手机在跑时写（/data 这时才挂着）。requireRunning。
//   - 不 restorecon：宿主机直接写出来的文件（没 security.selinux xattr）相机 provider 域能读；
//     restorecon 反而可能把它标成 vendor_data_file（相机域读不了）。手机-2 实测直接写就行（#231）。
//   - 坐标映射：注入器按 frame 头里的 sensor_w/sensor_h 把传感器读出坐标映射到帧像素。
//     谷歌模拟摄像头 EmulatedScene 的预览读出分辨率实测 1856×1392（#231），帧缩放到这个尺寸、
//     头里 sensor_w/h 也填它，预览 1:1 铺满。
//   - 方向：预览会把传感器图顺时针转 90°（后摄 sensor_orientation=90）。所以把上传图先逆时针转 90°，
//     转完预览里就是正的（#231 实测四色图转了 90°）。

const (
	camFrameMagic   = 0x46435050 // "PPCF"，和 host/camfeed/camfeed.cpp 的 kMagic 一致
	camFrameSensorW = 1856       // EmulatedScene 预览读出分辨率（#231 实测）
	camFrameSensorH = 1392
	// 上传原图最大 32 MB（帧本身固定 1856×1392×4≈10MB，原图不该比这大太多）。
	maxCamImage = 32 << 20
)

// camFrameLivePath 手机 /data 里注入器读的帧文件（宿主机侧路径）。
func (s *Service) camFrameLivePath(id string) string {
	return filepath.Join(s.dataDir(id), "vendor", "pp_camfeed", "frame.ppcf")
}

// HasCameraFrame 这台手机当前有没有设自定义摄像头画面（帧文件在不在）。
func (s *Service) HasCameraFrame(id string) bool {
	st, err := os.Stat(s.camFrameLivePath(id))
	return err == nil && st.Size() > camFrameHeaderSize
}

const camFrameHeaderSize = 32 // 8 个 uint32

// SetCameraFrame 把上传的图片设成这台手机的摄像头画面。手机要在跑（/data 挂着）。
func (s *Service) SetCameraFrame(ctx context.Context, id string, r io.Reader) error {
	if err := s.requireRunning(ctx, id, true); err != nil {
		return err
	}
	// 解码（限制大小，别让坏图把内存撑爆）。
	src, _, err := image.Decode(io.LimitReader(r, maxCamImage+1))
	if err != nil {
		return fmt.Errorf("%w：图片认不出（支持 jpg/png/gif）：%v", ErrInvalid, err)
	}
	frame := encodeCamFrame(src)

	// 写进手机 /data：先写临时文件再原子改名，注入器不会读到写一半的帧。
	dir := filepath.Dir(s.camFrameLivePath(id))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("建帧目录：%w", err)
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".frame.%d.tmp", time.Now().UnixNano()))
	if err := os.WriteFile(tmp, frame, 0o644); err != nil {
		return fmt.Errorf("写帧文件：%w", err)
	}
	if err := os.Rename(tmp, s.camFrameLivePath(id)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("换帧文件：%w", err)
	}
	return nil
}

// ClearCameraFrame 清掉自定义摄像头画面，回默认合成场景。
func (s *Service) ClearCameraFrame(ctx context.Context, id string) error {
	st := s.store.Snapshot()
	if _, err := st.Phone(id); err != nil {
		return err
	}
	if err := os.Remove(s.camFrameLivePath(id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删帧文件：%w", err)
	}
	return nil
}

// encodeCamFrame 把任意图片转成 frame.ppcf：逆时针转 90°（抵消预览的顺时针 90°）→
// 等比缩放居中铺进 1856×1392（黑边补齐，不拉伸变形，扫码才不糊）→ 加头 → RGBA8888 字节。
func encodeCamFrame(src image.Image) []byte {
	rot := rotate90CCW(src)
	out := fitLetterbox(rot, camFrameSensorW, camFrameSensorH)

	hdr := make([]byte, camFrameHeaderSize)
	binary.LittleEndian.PutUint32(hdr[0:], camFrameMagic)
	binary.LittleEndian.PutUint32(hdr[4:], camFrameSensorW)  // width
	binary.LittleEndian.PutUint32(hdr[8:], camFrameSensorH)  // height
	binary.LittleEndian.PutUint32(hdr[12:], 0)               // fmt = RGBA8888
	binary.LittleEndian.PutUint32(hdr[16:], camFrameSensorW) // sensor_w
	binary.LittleEndian.PutUint32(hdr[20:], camFrameSensorH) // sensor_h
	binary.LittleEndian.PutUint32(hdr[24:], uint32(time.Now().UnixNano())) // seq（变了注入器才重读）
	binary.LittleEndian.PutUint32(hdr[28:], 0)               // reserved
	return append(hdr, out.Pix...)
}

// rotate90CCW 逆时针转 90°，返回 RGBA。
func rotate90CCW(src image.Image) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	// 转完宽高互换
	dst := image.NewRGBA(image.Rect(0, 0, h, w))
	// 先把 src 画进一张 RGBA（统一像素存取、避免逐点 At 慢且含 alpha 预乘问题）
	rs := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rs, rs.Bounds(), src, b.Min, draw.Src)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			si := rs.PixOffset(x, y)
			// 逆时针 90°：src(x,y) → dst(y, w-1-x)
			di := dst.PixOffset(y, w-1-x)
			copy(dst.Pix[di:di+4], rs.Pix[si:si+4])
		}
	}
	return dst
}

// fitLetterbox 等比缩放 src 居中铺进 dw×dh，周围补黑；双线性采样。
func fitLetterbox(src *image.RGBA, dw, dh int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	// 填黑（不透明）
	for i := 3; i < len(out.Pix); i += 4 {
		out.Pix[i] = 255
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if sw == 0 || sh == 0 {
		return out
	}
	scale := float64(dw) / float64(sw)
	if sc := float64(dh) / float64(sh); sc < scale {
		scale = sc
	}
	cw, ch := scale*float64(sw), scale*float64(sh)
	offX, offY := (float64(dw)-cw)/2, (float64(dh)-ch)/2
	for oy := 0; oy < dh; oy++ {
		fy := (float64(oy) + 0.5 - offY) / scale
		if fy < 0 || fy >= float64(sh) {
			continue
		}
		for ox := 0; ox < dw; ox++ {
			fx := (float64(ox) + 0.5 - offX) / scale
			if fx < 0 || fx >= float64(sw) {
				continue
			}
			r, g, b, a := bilinear(src, fx-0.5, fy-0.5)
			di := out.PixOffset(ox, oy)
			out.Pix[di], out.Pix[di+1], out.Pix[di+2], out.Pix[di+3] = r, g, b, a
		}
	}
	return out
}

// bilinear 在 RGBA 上双线性采样（坐标用像素中心）。
func bilinear(src *image.RGBA, fx, fy float64) (uint8, uint8, uint8, uint8) {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	x0, y0 := int(fx), int(fy)
	if fx < 0 {
		x0 = 0
	}
	if fy < 0 {
		y0 = 0
	}
	x1, y1 := x0+1, y0+1
	if x0 > w-1 {
		x0 = w - 1
	}
	if y0 > h-1 {
		y0 = h - 1
	}
	if x1 > w-1 {
		x1 = w - 1
	}
	if y1 > h-1 {
		y1 = h - 1
	}
	dx, dy := fx-float64(x0), fy-float64(y0)
	if dx < 0 {
		dx = 0
	}
	if dy < 0 {
		dy = 0
	}
	at := func(x, y int) (float64, float64, float64, float64) {
		i := src.PixOffset(x, y)
		return float64(src.Pix[i]), float64(src.Pix[i+1]), float64(src.Pix[i+2]), float64(src.Pix[i+3])
	}
	r00, g00, b00, a00 := at(x0, y0)
	r10, g10, b10, a10 := at(x1, y0)
	r01, g01, b01, a01 := at(x0, y1)
	r11, g11, b11, a11 := at(x1, y1)
	lerp := func(a, b, t float64) float64 { return a + (b-a)*t }
	mix := func(v00, v10, v01, v11 float64) uint8 {
		top := lerp(v00, v10, dx)
		bot := lerp(v01, v11, dx)
		return uint8(lerp(top, bot, dy) + 0.5)
	}
	return mix(r00, r10, r01, r11), mix(g00, g10, g01, g11), mix(b00, b10, b01, b11), mix(a00, a10, a01, a11)
}
