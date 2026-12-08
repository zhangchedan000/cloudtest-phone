package phones

import (
	"encoding/binary"
	"image"
	"image/color"
	"os"
	"testing"
)

func TestEncodeCamFrame(t *testing.T) {
	// 一张 200×100 的图，左半红右半蓝。
	src := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			if x < 100 {
				src.Set(x, y, color.RGBA{255, 0, 0, 255})
			} else {
				src.Set(x, y, color.RGBA{0, 0, 255, 255})
			}
		}
	}
	frame := encodeCamFrame(src)

	wantSize := camFrameHeaderSize + camFrameSensorW*camFrameSensorH*4
	if len(frame) != wantSize {
		t.Fatalf("帧大小 = %d，想要 %d", len(frame), wantSize)
	}
	if got := binary.LittleEndian.Uint32(frame[0:]); got != camFrameMagic {
		t.Fatalf("magic = %#x，想要 %#x", got, camFrameMagic)
	}
	if w := binary.LittleEndian.Uint32(frame[4:]); w != camFrameSensorW {
		t.Fatalf("width = %d，想要 %d", w, camFrameSensorW)
	}
	if h := binary.LittleEndian.Uint32(frame[8:]); h != camFrameSensorH {
		t.Fatalf("height = %d，想要 %d", h, camFrameSensorH)
	}
	if f := binary.LittleEndian.Uint32(frame[12:]); f != 0 {
		t.Fatalf("fmt = %d，想要 0(RGBA8888)", f)
	}
	if sw := binary.LittleEndian.Uint32(frame[16:]); sw != camFrameSensorW {
		t.Fatalf("sensor_w = %d，想要 %d", sw, camFrameSensorW)
	}

	// 中心像素应是图的内容（非黑），证明缩放铺进去了。
	px := frame[camFrameHeaderSize:]
	ci := (camFrameSensorH/2*camFrameSensorW + camFrameSensorW/2) * 4
	if px[ci] == 0 && px[ci+1] == 0 && px[ci+2] == 0 {
		t.Fatalf("中心像素是黑的，图没铺进去")
	}
}

func TestRotate90CCW(t *testing.T) {
	// 2×1 图：左红右蓝。逆时针 90° 后变 1×2：上蓝下红。
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	src.Set(0, 0, color.RGBA{255, 0, 0, 255}) // 红
	src.Set(1, 0, color.RGBA{0, 0, 255, 255}) // 蓝
	rot := rotate90CCW(src)
	if rot.Bounds().Dx() != 1 || rot.Bounds().Dy() != 2 {
		t.Fatalf("转后尺寸 = %v，想要 1×2", rot.Bounds())
	}
	top := rot.RGBAAt(0, 0) // 应是蓝（原右）
	bot := rot.RGBAAt(0, 1) // 应是红（原左）
	if top.B != 255 || bot.R != 255 {
		t.Fatalf("逆时针 90° 结果不对：top=%v bot=%v（想要 上蓝下红）", top, bot)
	}
}

// TestGenFrameForManualCheck 不是常规测试：设了 PP_GEN_OUT 才跑，用真 encodeCamFrame 生成一张
// 方向明显的测试帧（顶红带、左绿带、其余白 + 偏上蓝块），写到 PP_GEN_OUT。
// 用来在真机上核对方向/铺图：PP_GEN_OUT=/x/frame.ppcf go test -run TestGenFrameForManualCheck ./internal/phones/
func TestGenFrameForManualCheck(t *testing.T) {
	out := os.Getenv("PP_GEN_OUT")
	if out == "" {
		t.Skip("设 PP_GEN_OUT 才生成")
	}
	W, H := 900, 1200 // 竖图
	src := image.NewRGBA(image.Rect(0, 0, W, H))
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			var c color.RGBA
			switch {
			case y < H*12/100:
				c = color.RGBA{230, 30, 30, 255} // 顶：红带
			case x < W*12/100:
				c = color.RGBA{30, 180, 60, 255} // 左：绿带
			case x > W*30/100 && x < W*70/100 && y > H*25/100 && y < H*45/100:
				c = color.RGBA{40, 80, 230, 255} // 偏上：蓝块（竖向不对称标记）
			default:
				c = color.RGBA{245, 245, 245, 255}
			}
			src.SetRGBA(x, y, c)
		}
	}
	if err := os.WriteFile(out, encodeCamFrame(src), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("写出 %s", out)
}
