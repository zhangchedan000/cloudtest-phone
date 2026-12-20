package phones

import (
	"context"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

func TestAudioProfileName(t *testing.T) {
	for _, tc := range []struct {
		driver string
		values map[string]any
		want   string
	}{
		{"", map[string]any{"marketName": "Xiaomi Civi 3", "model": "23046PNC9C", "socModel": "MT6896"}, "Xiaomi Civi 3 / MT6896"},
		{"", map[string]any{"model": "Phone", "boardPlatform": "Chip"}, "Phone / Chip"},
		{"", map[string]any{"device": "Phone"}, "Phone"},
		{"", map[string]any{"socModel": "Chip"}, "Chip"},
		{"", nil, "Primary Audio"},
		{"Lab Card", map[string]any{"model": "Phone"}, "Lab Card"},
	} {
		conf, _ := (AudioProfile{DriverName: tc.driver}).config(tc.values)
		if !strings.HasPrefix(conf, tc.want+"\nPrism Phone / AOSP\n") {
			t.Errorf("want %q, got %q", tc.want, conf)
		}
	}
}

func TestAudioProfileRoutes(t *testing.T) {
	off := false
	for _, tc := range []struct {
		a    AudioProfile
		want int
		back bool
	}{
		{AudioProfile{}, 10, false},
		{AudioProfile{Wired: &off, SCO: &off, Earpiece: &off}, 2, false},
		{AudioProfile{Mics: []AudioMic{{Description: "Main Mic"}, {Description: "Back Mic"}}}, 11, true},
	} {
		conf, back := tc.a.config(map[string]any{"marketName": "Phone", "socModel": "Chip"})
		if back != tc.back || !strings.HasPrefix(conf, "Phone / Chip\n") {
			t.Fatal(conf)
		}
		var doc struct {
			Ports []struct {
				Name string `xml:"tagName,attr"`
				Role string `xml:"role,attr"`
			} `xml:"devicePorts>devicePort"`
			Attached []string `xml:"attachedDevices>item"`
			Routes   []struct {
				Sink    string `xml:"sink,attr"`
				Sources string `xml:"sources,attr"`
			} `xml:"routes>route"`
		}
		policy := tc.a.policy(back)
		if err := xml.Unmarshal([]byte(policy), &doc); err != nil || len(doc.Ports) != tc.want {
			t.Fatalf("%v: %s", err, policy)
		}
		for _, n := range doc.Attached {
			if strings.HasPrefix(n, "BT") || strings.HasPrefix(n, "Wired") {
				t.Fatal(n)
			}
		}
		for _, p := range doc.Ports {
			found := false
			for _, r := range doc.Routes {
				if p.Role == "sink" && r.Sink == p.Name && r.Sources == "primary output" || p.Role == "source" && r.Sink == "primary input" && strings.Contains(","+r.Sources+",", ","+p.Name+",") {
					found = true
				}
			}
			if !found {
				t.Fatalf("unrouted port %s", p.Name)
			}
		}
	}
}

func TestAudioProfileBinds(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	svc.cfg.Tools = fstest.MapFS{"audio-lib.so": {Data: []byte("32")}, "audio-lib64.so": {Data: []byte("64")}}
	m := &Model{Audio: AudioProfile{DriverName: "Test\nCard", Author: "Lab", Mics: []AudioMic{{Description: strings.Repeat("话筒", 12)}}}}
	for _, id := range []string{"first", "second", "first"} {
		binds, err := svc.audioBinds(id, m, nil)
		if err != nil || len(binds) != 4 {
			t.Fatalf("%v %v", err, binds)
		}
		for _, b := range binds {
			if !strings.HasSuffix(b, ":ro") || !strings.Contains(b, "/"+id+"/audio/") {
				t.Fatal(b)
			}
		}
		data, err := os.ReadFile(filepath.Join(svc.phoneDir(id), "audio", "profile.conf"))
		if err != nil || !utf8.Valid(data) || strings.Count(string(data), "\n") != 3 || !strings.HasPrefix(string(data), audioText(m.Audio.DriverName, 191)+"\nLab\n") {
			t.Fatalf("%v %q", err, data)
		}
		m.Audio.DriverName += " v2"
	}
}

// Exercise the same import, catalog reload and bind paths used by the web API.
func newImportService(t *testing.T) *Service {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	svc, _, _ := newTestService(t, true, "software")
	tools := fstest.MapFS{"audio-lib.so": {Data: []byte("32")}, "audio-lib64.so": {Data: []byte("64")}}
	for _, name := range []string{"models/import-model.py", "extract-buildprops.py"} {
		data, err := os.ReadFile(filepath.Join("../../../host", name))
		if err != nil {
			t.Fatal(err)
		}
		tools[filepath.Base(name)] = &fstest.MapFile{Data: data}
	}
	svc.cfg.Tools = tools
	return svc
}

func TestAudioImportReload(t *testing.T) {
	svc := newImportService(t)
	for _, tc := range []struct {
		audio, expected string
		wired           bool
	}{
		{`{"driverName":"Lab One","author":"A","wiredHeadset":false,"mirInfo":[{"type":15,"description":"Mic A","location":1},{"type":25,"description":"Peripheral"}]}`, "Lab One\nA\n0 1 0 ? ? ? Mic A\n", false},
		{`{"driverName":"Lab Two","author":"B","microphones":[{"description":"Mic B","maxSpl":125}]}`, "Lab Two\nB\n0 0 0 ? 125 ? Mic B\n", true},
	} {
		input := `{"id":"test-audio","values":{"model":"Sample"},"audio":` + tc.audio + `}`
		res, err := svc.ImportModelsMode(context.Background(), map[string][]byte{"sample.json": []byte(input)}, "replace")
		if err != nil || res.Local != 1 {
			t.Fatalf("%v %v", err, res)
		}
		m := svc.model("test-audio")
		if m == nil {
			t.Fatal("import failed")
		}
		if _, err := svc.audioBinds("test", m, m.Values); err != nil {
			t.Fatal(err)
		}
		read := func(file string) string {
			data, err := os.ReadFile(filepath.Join(svc.phoneDir("test"), "audio", file))
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		if conf := read("profile.conf"); conf != tc.expected {
			t.Fatalf("got %q", conf)
		}
		if strings.Contains(read("primary_audio_policy_configuration.xml"), "OUT_WIRED_HEADSET") != tc.wired {
			t.Fatal("wrong wired policy")
		}
	}
}
