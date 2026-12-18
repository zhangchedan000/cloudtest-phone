package phones

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// Steps are a paired virtual device. Only opted-in profiles enable the sub-HAL.
func wantsSteps(m *Model) bool {
	if m == nil {
		return false
	}
	for _, s := range m.Sensors {
		if s.Type == 18 || s.Type == 19 {
			return true
		}
	}
	for _, v := range m.Features {
		switch strings.SplitN(v, "=", 2)[0] {
		case "android.hardware.sensor.stepdetector", "android.hardware.sensor.stepcounter":
			return true
		}
	}
	return false
}

var motionLock sync.Mutex

func (s *Service) stepBinds(p store.Phone) ([]string, error) {
	v := motionPlan(s.model(p.ModelID))
	if !managed(p) || (len(v.Channels) == 0 && v.Hinge == 0) {
		return nil, nil
	}
	if s.cfg.Tools == nil {
		return nil, fmt.Errorf("缺少虚拟运动模块")
	}
	so, err := fs.ReadFile(s.cfg.Tools, "sensors.virtual_steps.so")
	if err != nil {
		return nil, err
	}
	motionLock.Lock()
	defer motionLock.Unlock()
	dir := filepath.Join(s.phoneDir(p.ID), "motion")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	files := []struct {
		path, dst string
		b         []byte
	}{
		{"steps.so", "/vendor/lib64/hw/sensors.virtual_steps.so", so},
		{"hals.conf", "/vendor/etc/sensors/hals.conf", []byte("android.hardware.sensors@2.1-impl.mtk.so\nsensors.virtual_steps.so\n")},
		{"steps", "/vendor/etc/sensors/q1_steps", []byte("00000000000000000000\n")},
	}
	path := filepath.Join(dir, "scene")
	delete(trajectories, path)
	if err := initScene(path, v); err != nil {
		return nil, err
	}
	binds := []string{filepath.Join(path, "state") + ":/vendor/etc/sensors/q1_state:ro", filepath.Join(path, "channels") + ":/vendor/etc/sensors/q1_channels:ro"}
	for _, v := range files {
		f := filepath.Join(dir, v.path)
		if err := os.WriteFile(f, v.b, 0644); err != nil {
			return nil, err
		}
		if err := os.Chmod(f, 0644); err != nil {
			return nil, err
		}
		binds = append(binds, f+":"+v.dst+":ro")
	}
	return binds, nil
}

// QueueSteps adds a bounded, explicit test trajectory at four steps/second.
func (s *Service) QueueSteps(ctx context.Context, id string, count int) error {
	if count < 1 || count > 100 {
		return fmt.Errorf("%w: 步数应为 1 至 100", ErrInvalid)
	}
	if err := s.requireRunning(ctx, id, true); err != nil {
		return err
	}
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil || !managed(*p) || !wantsSteps(s.model(p.ModelID)) {
		return fmt.Errorf("%w: 当前档案未启用计步", ErrInvalid)
	}
	motionLock.Lock()
	defer motionLock.Unlock()
	f := filepath.Join(s.phoneDir(id), "motion", "steps")
	b, err := os.ReadFile(f)
	if err != nil {
		return err
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
	if err != nil || v+uint64(count) > 16777216 {
		return ErrInvalid
	}
	out, err := os.OpenFile(f, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = out.WriteAt([]byte(fmt.Sprintf("%020d\n", v+uint64(count))), 0)
	if err == nil {
		s.cancelStationary(id)
	}
	return err
}

// Caller holds motionLock.
func (s *Service) cancelStationary(id string) {
	if r := trajectories[filepath.Join(s.phoneDir(id), "motion", "scene")]; r != nil && r.still {
		r.serial++
		r.still = false
	}
}
