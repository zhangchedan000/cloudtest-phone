package phones

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func storedZIP(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for name, data := range entries {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestPowerImportOriginal(t *testing.T) {
	s := newImportService(t)
	var png0, png1 bytes.Buffer
	th := powerAnimationFor(nil).Boot
	if err := png.Encode(&png0, powerFrame(th, 0, false)); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&png1, powerFrame(th, 4, false)); err != nil {
		t.Fatal(err)
	}
	media := func(background string) []byte {
		return storedZIP(t, map[string][]byte{
			"desc.txt":       []byte("300 300 25\np 1 3 part0 " + background + "\nc 0 0 part1\n"),
			"part0/trim.txt": []byte("216x216+41+42\n216x216+42+43\n"),
			"part0/b.png":    png1.Bytes(), "part0/a.png": png0.Bytes(), "part1/a.png": png1.Bytes(),
		})
	}
	boot, dark, shutdown := media("#012345"), media("#123456"), media("#234567")
	model := []byte(`{"id":"power-test","brand":"Example","model":"Model X","values":{},"androidVersions":[14]}`)
	files := map[string][]byte{"model.json": model, "product/media/bootanimation.zip": boot, "media/bootanimation-dark.zip": dark, "system/media/shutdownanimation.zip": shutdown}
	ctx := context.Background()
	if _, err := s.ImportModels(ctx, map[string][]byte{"model.zip": storedZIP(t, files)}); err != nil {
		t.Fatal(err)
	}
	m := s.model("power-test")
	if m == nil || len(m.powerMedia) != 3 {
		t.Fatalf("未载入三个原件：%v", m)
	}
	a := powerAnimationFor(m)
	check := func() {
		binds, err := s.powerBinds(a)
		if err != nil || len(binds) != 3 {
			t.Fatal(err, binds)
		}
		for i, want := range [][]byte{boot, dark, shutdown} {
			data, err := os.ReadFile(strings.Split(binds[i], ":")[0])
			if err != nil || !bytes.Equal(data, want) {
				t.Fatalf("挂载的动画 %d 不是原件：%v", i, err)
			}
		}
	}
	check()
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "cache", "power-v1")); !os.IsNotExist(err) {
		t.Fatal("已有原件仍然生成动画")
	}
	p, err := s.Create(CreateRequest{Name: "Original", ModelID: m.ID, AndroidVersion: 14, ProxyID: DirectDevProxyID})
	if err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("%x", sha256.Sum256(boot))
	if s.List(ctx)[0].PowerAnimation.Boot.Asset != key {
		t.Fatal("投屏动画不匹配")
	}
	idx, f, err := s.OpenPowerArchive(p.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if idx.FPS != 25 || len(idx.Parts) != 2 || idx.Parts[0].Pause != 3 || idx.Parts[0].Background != "#012345" {
		t.Fatal(idx)
	}
	frame := idx.Parts[0].Frames[0]
	data, err := io.ReadAll(io.NewSectionReader(f, frame.Offset, int64(frame.Size)))
	if err != nil || !bytes.Equal(data, png0.Bytes()) || frame.X != 41 || frame.Y != 42 {
		t.Fatal(frame, err)
	}
	if _, _, err := s.OpenPowerArchive(p.ID, "../../other"); err == nil {
		t.Fatal("允许读取未匹配文件")
	}
	if _, err := s.ImportModelsMode(ctx, map[string][]byte{"params.json": model}, "replace"); err != nil {
		t.Fatal(err)
	}
	a = powerAnimationFor(s.model(m.ID))
	check()
	// 新导入只带参数的别名机型复用精确匹配的原件，同品牌另一款不能串用。
	alias := bytes.Replace(model, []byte("power-test"), []byte("same-model"), 1)
	other := bytes.Replace(bytes.Replace(model, []byte("power-test"), []byte("other-model"), 1), []byte("Model X"), []byte("Model Y"), 1)
	if _, err := s.ImportModels(ctx, map[string][]byte{"same.json": alias, "other.json": other}); err != nil {
		t.Fatal(err)
	}
	if powerAnimationFor(s.model("same-model")).Boot.Asset != key || powerAnimationFor(s.model("other-model")).Boot.Asset != "" {
		t.Fatal("同品牌型号匹配错误")
	}
	files["system/media/shutdownanimation.zip"] = storedZIP(t, map[string][]byte{"desc.txt": []byte("2 2 25\np 0 0 part0\n"), "part0/a.png": []byte("not a png")})
	if _, err := s.ImportModelsMode(ctx, map[string][]byte{"bad.zip": storedZIP(t, files)}, "replace"); err != nil {
		t.Fatal(err)
	}
	a = powerAnimationFor(s.model(m.ID))
	if a.Boot.Asset != key || a.Shutdown.Asset != "" {
		t.Fatalf("应只回退关机动画：%+v", a)
	}
	binds, err := s.powerBinds(a)
	if err != nil || !strings.Contains(binds[2], "power-v1") {
		t.Fatal(binds, err)
	}
}
