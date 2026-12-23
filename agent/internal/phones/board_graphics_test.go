package phones

import (
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

func TestBoardGraphicsScope(t *testing.T) {
	gpu := &GPUInfo{Renderer: "Imported GPU"}
	s := &Service{cfg: Config{GPUMode: "host", GPUFamily: "Board"},
		models: []Model{{ID: "future", Tier: "disguised", GPUFamily: "Imported", GPU: gpu, Hardware: "chip"}}}
	for _, version := range []int{15, 16} {
		p := store.Phone{ModelID: "future", AndroidVersion: version, Gapps: true, BoardGPU: true}
		m := s.graphicsModel(p)
		if m.GPU != nil || m.GPUFamily != "Board" || m.Hardware != "chip" || !m.Disguised() {
			t.Fatal("invalid runtime view")
		}
		if s.model(p.ModelID).GPU != gpu || s.model(p.ModelID).GPUFamily != "Imported" {
			t.Fatal("catalog mutated")
		}
		p.Gapps = false
		if s.graphicsModel(p).GPU != gpu {
			t.Fatal("changed non-Play image")
		}
	}
	p := store.Phone{ModelID: "future", Gapps: true, AndroidVersion: 14, BoardGPU: true}
	if s.boardGraphics(p) {
		t.Fatal("changed unsupported OS")
	}
	p.AndroidVersion = 16
	s.cfg.GPUMode = "guest"
	if s.boardGraphics(p) {
		t.Fatal("changed guest renderer")
	}
	s.cfg.GPUMode, p.BoardGPU = "host", false
	if s.graphicsModel(p).GPU != gpu {
		t.Fatal("changed default policy")
	}
}

func TestBoardGraphicsPerPhone(t *testing.T) {
	s, fd, st := newTestService(t, true, "Mali-G610")
	s.cfg.GPUMode = "host"
	s.cfg.GappsImages = map[int]string{15: "a", 16: "b"}
	s.cfg.Images[15] = "plain"
	on, off := true, false
	for _, v := range []int{15, 16} {
		req := CreateRequest{Name: "test", ModelID: "nothing-phone-2a", AndroidVersion: v, Gapps: true}
		p, err := s.Create(req)
		if err != nil || p.BoardGPU {
			t.Fatalf("default %+v %v", p, err)
		}
		req.BoardGPU = true
		q, err := s.Create(req)
		if err != nil || !q.BoardGPU {
			t.Fatalf("board %v", err)
		}
		name := containerName(p.ID)
		fd.created[name] = fd.created[containerName(q.ID)]
		fd.running[name] = true
		if s.Save(p.ID, SaveRequest{BoardGPU: &on}) == nil {
			t.Fatal("live switch")
		}
		fd.running[name] = false
		if err := s.Save(p.ID, SaveRequest{BoardGPU: &on}); err != nil {
			t.Fatal(err)
		}
		if err := s.Save(q.ID, SaveRequest{BoardGPU: &off}); err != nil {
			t.Fatal(err)
		}
		snap := st.Snapshot()
		a, _ := snap.Phone(p.ID)
		b, _ := snap.Phone(q.ID)
		if !s.boardGraphics(*a) || s.boardGraphics(*b) {
			t.Fatal("phone isolation")
		}
		if v == 15 {
			if err := s.Save(p.ID, SaveRequest{Gapps: &off}); err != nil {
				t.Fatal(err)
			}
			if err := s.Save(p.ID, SaveRequest{BoardGPU: &on}); err == nil {
				t.Fatal("non-store allowed")
			}
		}
	}
}
