package phones

import (
	"context"
	"fmt"
	"github.com/zhangchedan000/prism-phone/agent/internal/sensors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Only private files are writable. Guest bind mounts are read-only. No host
// temperature, throttling or thermal safety controls are read or altered.
var thermalMu sync.Mutex

type heatRun struct {
	seed   int64
	rise   int
	base   int
	serial uint64
}

var heating = map[string]*heatRun{}

func writeZones(dir string, h *heatRun) error {
	for i, v := range sensors.ThermalZonesFor(h.seed, h.base) {
		t := v.MilliC + h.rise
		if v.Type == "mtktsbattery" {
			t = h.base
		}
		f := filepath.Join(dir, "zone"+strconv.Itoa(i))
		if err := os.WriteFile(f, []byte(fmt.Sprintf("%06d\n", t)), 0644); err != nil {
			return err
		}
		if err := os.Chmod(f, 0644); err != nil {
			return err
		}
	}
	return nil
}
func resetZones(dir string, seed int64, temp int) error {
	thermalMu.Lock()
	defer thermalMu.Unlock()
	h := &heatRun{seed: seed, base: temp * 100}
	if err := writeZones(dir, h); err != nil {
		return err
	}
	heating[dir] = h
	return nil
}
func syncZones(dir string, temp int) error {
	thermalMu.Lock()
	defer thermalMu.Unlock()
	if h := heating[dir]; h != nil {
		h.base = temp * 100
		return writeZones(dir, h)
	}
	return nil
}
func dropZones(dir string) {
	thermalMu.Lock()
	defer thermalMu.Unlock()
	delete(heating, dir)
}

// Explicit virtual thermal test. Rise decays automatically within 12 seconds.
func (s *Service) TestHeat(ctx context.Context, id string, rise int) error {
	if rise < 0 || rise > 12 {
		return ErrInvalid
	}
	defer s.plocks.lock(id)()
	if err := s.requireRunning(ctx, id, true); err != nil {
		return err
	}
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil || !virtualPower(*p) {
		return ErrInvalid
	}
	dir := filepath.Join(s.phoneDir(id), "q1-power")
	thermalMu.Lock()
	defer thermalMu.Unlock()
	h := heating[dir]
	if h == nil {
		bs, err := os.ReadFile(filepath.Join(dir, "battery", "temp"))
		if err != nil {
			return err
		}
		tmp, err := strconv.Atoi(strings.TrimSpace(string(bs)))
		if err != nil {
			return err
		}
		h = &heatRun{seed: sensorSpec(*p, st, s.resolvedValues(*p, st)).Seed, base: tmp * 100}
		heating[dir] = h
	}
	h.serial++
	h.rise = rise * 1000
	if err := writeZones(dir, h); err != nil {
		return err
	}
	if rise > 0 {
		go func(serial uint64) {
			for {
				time.Sleep(time.Second)
				thermalMu.Lock()
				if heating[dir] != h || h.serial != serial {
					thermalMu.Unlock()
					return
				}
				h.rise -= 1000
				err := writeZones(dir, h)
				done := h.rise == 0 || err != nil
				thermalMu.Unlock()
				if done {
					return
				}
			}
		}(h.serial)
	}
	return nil
}
