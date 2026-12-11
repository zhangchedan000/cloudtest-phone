package api

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestShrinkToJPEG(t *testing.T) {
	// 108×246 的「截图」：上半红、下半蓝
	src := image.NewNRGBA(image.Rect(0, 0, 108, 246))
	for y := 0; y < 246; y++ {
		for x := 0; x < 108; x++ {
			c := color.NRGBA{200, 0, 0, 255}
			if y >= 123 {
				c = color.NRGBA{0, 0, 200, 255}
			}
			src.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, src)

	jpg, w, h, err := shrinkToJPEG(buf.Bytes(), 54, 75)
	if err != nil || w != 108 || h != 246 {
		t.Fatalf("原图尺寸不对：%d×%d %v", w, h, err)
	}
	out, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatal(err)
	}
	if b := out.Bounds(); b.Dx() != 54 || b.Dy() != 123 {
		t.Fatalf("缩小后尺寸不对：%v", b)
	}
	r, _, bl, _ := out.At(10, 10).RGBA()
	r2, _, bl2, _ := out.At(10, 110).RGBA()
	if r>>8 < 150 || bl>>8 > 60 || bl2>>8 < 150 || r2>>8 > 60 {
		t.Fatalf("颜色不对：上 r=%d b=%d，下 r=%d b=%d", r>>8, bl>>8, r2>>8, bl2>>8)
	}
	if len(jpg) >= buf.Len()*4 {
		t.Fatalf("JPEG 不应比原图大很多：%d vs %d", len(jpg), buf.Len())
	}
	// 本来就比要求的小：不缩
	if _, _, _, err := shrinkToJPEG(buf.Bytes(), 500, 75); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := shrinkToJPEG([]byte("不是图片"), 54, 75); err == nil {
		t.Fatal("坏数据应报错")
	}
}

// 原始截图（screencap 不加 -p）走快路：和 PNG 路缩出来的一模一样；头 12 / 16 字节都认；格式不认识、长度不对都报错（调用方退回 PNG）。
func TestRawToJPEGMatchesPNGPath(t *testing.T) {
	const w, h = 108, 246
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = uint8(x*2), uint8(y), uint8(x+y), 255
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	want, ww, wh, err := shrinkToJPEG(pngBuf.Bytes(), 54, 75)
	if err != nil {
		t.Fatal(err)
	}
	for _, hdr := range []int{12, 16} {
		raw := make([]byte, hdr, hdr+len(img.Pix))
		binary.LittleEndian.PutUint32(raw[0:], w)
		binary.LittleEndian.PutUint32(raw[4:], h)
		binary.LittleEndian.PutUint32(raw[8:], 1)
		raw = append(raw, img.Pix...)
		got, gw, gh, err := rawToJPEG(raw, 54, 75)
		if err != nil {
			t.Fatalf("头 %d 字节：%v", hdr, err)
		}
		if gw != ww || gh != wh || !bytes.Equal(got, want) {
			t.Fatalf("头 %d 字节：和 PNG 路结果不一样（%dx%d vs %dx%d）", hdr, gw, gh, ww, wh)
		}
	}
	bad := func(format uint32, extra int) []byte {
		raw := make([]byte, 16)
		binary.LittleEndian.PutUint32(raw[0:], w)
		binary.LittleEndian.PutUint32(raw[4:], h)
		binary.LittleEndian.PutUint32(raw[8:], format)
		return append(raw, make([]byte, w*h*4+extra)...)
	}
	for name, raw := range map[string][]byte{"RGB_565": bad(4, 0), "长度不对": bad(1, 7), "太短": {1, 2, 3}, "是 PNG": pngBuf.Bytes()} {
		if _, _, _, err := rawToJPEG(raw, 54, 75); err == nil {
			t.Fatalf("%s：应该报错（退回 PNG 路）", name)
		}
	}
}
