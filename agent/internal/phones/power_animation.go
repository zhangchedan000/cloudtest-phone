package phones

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Animation settings are resolved on demand so a model reload also updates existing phones.
type powerTheme struct {
	Asset   string `json:"asset,omitempty"`
	archive *PowerArchive
	dark    *PowerArchive
	Style   string `json:"style"`
	Color   string `json:"color"`
	Count   int    `json:"count"`
}
type powerAnimation struct {
	Label    string     `json:"label"`
	Boot     powerTheme `json:"boot"`
	Shutdown powerTheme `json:"shutdown"`
}

func powerAnimationFor(m *Model) powerAnimation {
	if m == nil {
		m = &Model{ID: "Android"}
	}
	field := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m.Values[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.Join(strings.Fields(v), " ")
			}
		}
		return ""
	}
	brand := strings.ToLower(field("brand", "manufacturer"))
	label := field("marketName", "model", "device", "brand")
	if label == "" {
		label = m.ID
	}
	seed := sha256.Sum256([]byte(strings.ToLower(brand + "|" + field("model", "device") + "|" + label)))
	style := []string{"orbit", "bloom", "wave"}[seed[0]%3]
	tint := []string{"#68DAFF", "#C6A3FF", "#FF947A", "#61EAC0", "#FFC46F"}[seed[1]%5]
	switch brand {
	case "xiaomi", "小米", "mi":
		style, tint = "orbit", "#FF8847"
	case "redmi", "红米":
		style, tint = "bloom", "#FF6056"
	case "poco", "realme", "真我":
		style, tint = "wave", "#FFD046"
	case "samsung", "三星":
		style, tint = "orbit", "#679AFF"
	case "oppo":
		style, tint = "bloom", "#51E8B0"
	case "vivo", "iqoo":
		style, tint = "wave", "#9392FF"
	case "oneplus", "一加", "nothing":
		style, tint = "orbit", "#FF515C"
	case "huawei", "华为", "honor", "荣耀":
		style, tint = "bloom", "#7DDCFF"
	}
	// A small per-model tint shift keeps the palette consistent across a brand.
	base, _ := strconv.ParseUint(tint[1:], 16, 24)
	shift := func(c byte, delta byte) int { return min(255, max(0, int(c)+int(delta%31)-15)) }
	tint = fmt.Sprintf("#%02X%02X%02X", shift(byte(base>>16), seed[3]), shift(byte(base>>8), seed[4]), shift(byte(base), seed[5]))
	options, _ := m.Values["powerAnimation"].(map[string]any)
	theme := func(phase string) powerTheme {
		t := powerTheme{Style: style, Color: tint, Count: 10 + int(seed[2]%7)}
		t.archive = m.powerMedia[phase+"animation.zip"]
		if phase == "boot" {
			t.dark = m.powerMedia["bootanimation-dark.zip"]
			if t.archive == nil {
				t.archive = t.dark
			}
		}
		if t.archive != nil {
			t.Asset = t.archive.key
		}
		// The importer supplies data only, never filenames, URLs or executable artwork.
		o, _ := options[phase].(map[string]any)
		if s, _ := o["style"].(string); s == "orbit" || s == "wave" || s == "bloom" {
			t.Style = s
		}
		if c, _ := o["color"].(string); len(c) == 7 && c[0] == '#' {
			if _, err := strconv.ParseUint(c[1:], 16, 24); err == nil {
				t.Color = strings.ToUpper(c)
			}
		}
		return t
	}
	return powerAnimation{label, theme("boot"), theme("shutdown")}
}

const powerFrames = 36
const powerSize = 216

// One 1.5 s loop. Normalized coordinates match PowerAnimation.tsx.
// The highlighted crest follows the ring (or traverses the wave).
func powerFrame(t powerTheme, frame int, off bool) image.Image {
	im := image.NewRGBA(image.Rect(0, 0, powerSize, powerSize))
	rgb, _ := strconv.ParseUint(t.Color[1:], 16, 24)
	phase := float64(frame) / powerFrames
	scale := 1.0
	if off {
		phase = -phase
		scale = .74
	}
	for i := 0; i < t.Count; i++ {
		f := float64(i) / float64(t.Count)
		a := 2 * math.Pi * f
		x, y := math.Sin(a), -math.Cos(a)
		v := math.Pow(.5+.5*math.Cos(2*math.Pi*(f-phase)), 2)
		cx, cy, dx, dy, r := x*65, y*65, 0., 0., 4+7*v
		switch t.Style {
		case "wave":
			cx, cy = (float64(i)/float64(t.Count-1)-.5)*164, 0
			dy, r = 6+50*v, 62/float64(t.Count)
		case "bloom":
			cx, cy = x*57, y*57
			dx, dy, r = x*(6+22*v), y*(6+22*v), 6
		}
		channel := func(c byte) byte { return byte((float64(c)*(1-.55*v) + 255*.55*v) * (.38 + .62*v)) }
		ink := color.RGBA{channel(byte(rgb >> 16)), channel(byte(rgb >> 8)), channel(byte(rgb)), 255}
		drawCapsule(im, 108+cx*scale, 108+cy*scale, dx*scale, dy*scale, r*scale, ink)
	}
	return im
}

// Antialias the round ends and edges without supersampling the entire display.
func drawCapsule(im *image.RGBA, x, y, dx, dy, r float64, ink color.RGBA) {
	w, h := math.Abs(dx)+r+1, math.Abs(dy)+r+1
	for j := int(y - h); j <= int(y+h); j++ {
		for i := int(x - w); i <= int(x+w); i++ {
			u, v := float64(i)+.5-x, float64(j)+.5-y
			if d := dx*dx + dy*dy; d > 0 {
				k := min(1., max(-1., (u*dx+v*dy)/d))
				u, v = u-k*dx, v-k*dy
			}
			alpha := min(1., r+.5-math.Hypot(u, v))
			if alpha > 0 {
				im.SetRGBA(i, j, color.RGBA{uint8(float64(ink.R) * alpha), uint8(float64(ink.G) * alpha), uint8(float64(ink.B) * alpha), uint8(255 * alpha)})
			}
		}
	}
}

type pngBuffers struct{ buf *png.EncoderBuffer }

func (b *pngBuffers) Get() *png.EncoderBuffer  { return b.buf }
func (b *pngBuffers) Put(p *png.EncoderBuffer) { b.buf = p }

func writePowerZip(w io.Writer, t powerTheme, off bool) error {
	z := zip.NewWriter(w)
	entry := func(name string) (io.Writer, error) {
		return z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	}
	desc, err := entry("desc.txt")
	if err != nil {
		return err
	}
	// Android centers the square. 'p' lets it exit mid-loop as soon as boot finishes.
	if _, err = fmt.Fprintf(desc, "%d %d 24\np 0 0 part0 #000000\n", powerSize, powerSize); err != nil {
		return err
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: &pngBuffers{}}
	for i := 0; i < powerFrames; i++ {
		f, err := entry(fmt.Sprintf("part0/%03d.png", i))
		if err != nil {
			return err
		}
		if err = enc.Encode(f, powerFrame(t, i, off)); err != nil {
			return err
		}
	}
	return z.Close()
}

// Share immutable archives across phones. Publish only closed, complete ZIPs.
func (s *Service) powerBinds(a powerAnimation) ([]string, error) {
	dir := filepath.Join(s.cfg.DataDir, "cache", "power-v1")
	var binds []string
	for i, t := range []powerTheme{a.Boot, a.Shutdown} {
		name := fmt.Sprintf("%s-%s-%d-%d.zip", t.Style, t.Color[1:], t.Count, i)
		path := filepath.Join(dir, name)
		if t.archive.available() {
			path = t.archive.file
		} else if st, err := os.Stat(path); err != nil || st.Size() == 0 {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return nil, err
			}
			if err := savePowerZip(dir, path, t, i == 1); err != nil {
				return nil, err
			}
		}
		targets := []string{"bootanimation", "bootanimation-dark"}
		if i == 1 {
			targets = []string{"shutdownanimation"}
		}
		for _, target := range targets {
			src := path
			if target == "bootanimation-dark" && t.dark.available() {
				src = t.dark.file
			}
			binds = append(binds, src+":/product/media/"+target+".zip:ro")
		}
	}
	return binds, nil
}

func savePowerZip(dir, path string, t powerTheme, off bool) error {
	f, err := os.CreateTemp(dir, ".power-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = writePowerZip(f, t, off)
	if err == nil {
		err = f.Chmod(0644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
