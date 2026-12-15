package phones

import (
	"archive/zip"
	"context"
	"errors"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPowerAnimationModel(t *testing.T) {
	values := map[string]any{"brand": "Xiaomi", "model": "TEST1", "marketName": "Xiaomi Civi 3"}
	m := &Model{ID: "first", Values: values}
	a := powerAnimationFor(m)
	m.ID = "new-import"
	if a != powerAnimationFor(m) || a.Label != "Xiaomi Civi 3" || a.Boot.Style != "orbit" {
		t.Fatal(a)
	}
	values["model"] = "TEST2"
	if a.Boot == powerAnimationFor(m).Boot {
		t.Fatal("model was ignored")
	}
	values["brand"] = "New brand"
	b := powerAnimationFor(m)
	values["powerAnimation"] = map[string]any{
		"boot":     map[string]any{"style": "wave", "color": "#aabbcc"},
		"shutdown": map[string]any{"style": "../../file", "color": "#zzzzzz"},
	}
	c := powerAnimationFor(m)
	if c.Boot.Style != "wave" || c.Boot.Color != "#AABBCC" || c.Shutdown != b.Shutdown {
		t.Fatal(c)
	}
	if powerAnimationFor(nil).Label != "Android" {
		t.Fatal("missing fallback")
	}
}

func TestPowerArchiveAndBinds(t *testing.T) {
	svc, fd, _ := newTestService(t, true, "Mali-G610")
	p, err := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = svc.Start(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	spec := fd.created[containerName(p.ID)]
	a := svc.List(ctx)[0].PowerAnimation
	if a.Label != "POCO X4 GT" || a.Boot.Style != "wave" {
		t.Fatal(a)
	}
	cmd := strings.Join(spec.Cmd, " ")
	if !strings.Contains(cmd, "debug.sf.nobootanimation=0") || !strings.Contains(cmd, "ro.init.shutdown_animation=1") {
		t.Fatal(cmd)
	}
	binds, err := svc.powerBinds(a)
	if err != nil || len(binds) != 3 {
		t.Fatal(binds, err)
	}
	for i, name := range []string{"bootanimation", "bootanimation-dark", "shutdownanimation"} {
		src, _, ok := strings.Cut(binds[i], ":/product/media/"+name+".zip:ro")
		if !ok || !strings.Contains(strings.Join(spec.Binds, " "), binds[i]) {
			t.Fatal(binds)
		}
		z, err := zip.OpenReader(src)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		if len(z.File) != 1+powerFrames {
			t.Fatal(len(z.File))
		}
		for _, f := range z.File {
			if f.Method != zip.Store {
				t.Fatal(f.Name)
			}
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			if f.Name == "desc.txt" {
				b, err := io.ReadAll(r)
				if err != nil || string(b) != "216 216 24\np 0 0 part0 #000000\n" {
					t.Fatal(string(b), err)
				}
			} else {
				im, err := png.Decode(r)
				if err != nil || im.Bounds().Dx() != powerSize || im.Bounds().Dy() != powerSize {
					t.Fatal(f.Name, err)
				}
			}
			r.Close()
		}
	}
}

type observedPowerDocker struct {
	*fakeDocker
	observe func(string)
	fail    bool
}

func (d *observedPowerDocker) StopContainer(ctx context.Context, name string, n int) error {
	d.observe("restart-stop")
	if d.fail {
		return errors.New("stop failed")
	}
	return d.fakeDocker.StopContainer(ctx, name, n)
}
func (d *observedPowerDocker) StartContainer(ctx context.Context, name string) error {
	d.observe("restart-start")
	return d.fakeDocker.StartContainer(ctx, name)
}
func TestRestartPhases(t *testing.T) {
	svc, fd, _ := newTestService(t, true, "Mali-G610")
	p, err := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = svc.Start(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	var phases []string
	d := &observedPowerDocker{fakeDocker: fd, observe: func(want string) {
		phase := svc.List(ctx)[0].PowerPhase
		if phase == nil || *phase != want {
			t.Fatal(want, phase)
		}
		phases = append(phases, *phase)
	}}
	svc.docker = d
	for _, fail := range []bool{true, false} {
		d.fail = fail
		phases = nil
		err := svc.Restart(ctx, p.ID)
		if (err != nil) != fail || svc.List(ctx)[0].PowerPhase != nil {
			t.Fatal(err)
		}
		if fail && len(phases) != 1 || !fail && len(phases) != 2 {
			t.Fatal(phases)
		}
	}
}

func TestPowerAnimationBuildProp(t *testing.T) {
	svc, _, _ := newTestService(t, true, "Mali-G610")
	svc.run = powerImageRunner{}
	dir := filepath.Join(svc.cfg.DataDir, "cache", "buildprop3", "123456789abc")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"done": "", "3": "debug.sf.nobootanimation=1\ndebug.other=1\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	binds, err := svc.prepareBuildProps(context.Background(), "test", "image", []string{"debug.sf.nobootanimation=0", "debug.other=0"}, nil)
	if err != nil || len(binds) != 1 {
		t.Fatal(binds, err)
	}
	b, err := os.ReadFile(strings.Split(binds[0], ":")[0])
	if err != nil || string(b) != "debug.sf.nobootanimation=0\ndebug.other=1\n" {
		t.Fatal(string(b), err)
	}
}

type powerImageRunner struct{}

func (powerImageRunner) Run(context.Context, string, ...string) (string, error) {
	return "sha256:123456789abc", nil
}
