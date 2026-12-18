package phones

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Q1 virtual test capabilities. Preserve wake and non-wake channels independently.
type MotionChannel struct {
	Type  int `json:"type"`
	Flags int `json:"flags"`
}
type virtualPlan struct {
	Channels []MotionChannel
	Hinge    float64
	Notes    []string
}

func (v virtualPlan) has(t int) bool {
	if t == 36 {
		return v.Hinge > 0
	}
	for _, c := range v.Channels {
		if c.Type == t {
			return true
		}
	}
	return false
}
func motionPlan(m *Model) virtualPlan {
	var v virtualPlan
	if m == nil {
		return v
	}
	seen := map[MotionChannel]bool{}
	add := func(t, flags int) {
		c := MotionChannel{t, flags}
		if !seen[c] {
			seen[c] = true
			v.Channels = append(v.Channels, c)
		}
	}
	if wantsSteps(m) {
		add(18, 6)
		add(19, 2)
	}
	for _, s := range m.Sensors {
		t := s.Type
		var flags int
		switch t {
		case 17, 25:
			flags = 5
		case 22:
			flags = 7
		case 27:
			flags = 2 | (s.Flags & 1)
		case 29, 30:
			flags = 4 | (s.Flags & 1)
		case 36:
			if v.Hinge != 0 {
				v.Notes = append(v.Notes, "多个铰链记录待确认轴号，暂用第一轴")
				continue
			}
			if s.MaxRange < 0 || s.MaxRange > 360 {
				v.Notes = append(v.Notes, "铰链范围无效")
				continue
			}
			v.Hinge = s.MaxRange
			if v.Hinge == 0 {
				v.Hinge = 180
				v.Notes = append(v.Notes, "铰链默认 180°")
			}
			continue
		default:
			continue
		}
		if s.Flags&7 != flags {
			v.Notes = append(v.Notes, fmt.Sprintf("类型 %d 按标准模式 %d 注册", t, flags))
		}
		add(t, flags)
	}
	if _, ok := parseFeatureList(m.Features)["android.hardware.sensor.hinge_angle"]; ok && v.Hinge == 0 {
		v.Notes = append(v.Notes, "仅有铰链特性，缺少有效角度数据源")
	}
	sort.Slice(v.Channels, func(i, j int) bool {
		a, b := v.Channels[i], v.Channels[j]
		if a.Type == b.Type {
			return a.Flags < b.Flags
		}
		return a.Type < b.Type
	})
	return v
}

// Each scenario file is mounted read-only in Android. Each boot has a new identity.
type scene struct {
	Significant, Tilt, Pickup, Motion, Direction, Still int
	X, Y, Z, Angle, Impulse                             float64
	Epoch                                               int64
}

func readScene(dir string) (scene, error) {
	var s scene
	b, e := os.ReadFile(filepath.Join(dir, "state"))
	if e != nil {
		return s, e
	}
	_, e = fmt.Sscan(string(b), &s.Significant, &s.Tilt, &s.Pickup, &s.Motion, &s.Direction, &s.X, &s.Y, &s.Z, &s.Angle, &s.Impulse, &s.Epoch, &s.Still)
	return s, e
}
func (s scene) save(dir string) error {
	// Fixed-size positional write keeps the inode of the read-only bind mount.
	path := filepath.Join(dir, "state")
	data := fmt.Sprintf("%d %d %d %d %d %.7f %.7f %.7f %.5f %.5f %d %d\n", s.Significant, s.Tilt, s.Pickup, s.Motion, s.Direction, s.X, s.Y, s.Z, s.Angle, s.Impulse, s.Epoch, s.Still)
	if len(data) > 256 {
		return fmt.Errorf("motion state overflow")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, e := f.Stat(); e != nil {
		return e
	} else if info.Mode().Perm() != 0644 {
		if err = f.Chmod(0644); err != nil {
			return err
		}
	}
	_, err = f.WriteAt([]byte(fmt.Sprintf("%-256s", data)), 0)
	return err
}
func initScene(dir string, v virtualPlan) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0755); err != nil {
		return err
	}
	var cfg strings.Builder
	fmt.Fprintf(&cfg, "%.5f\n", v.Hinge)
	if v.Hinge > 0 {
		fmt.Fprintln(&cfg, "36 3")
	}
	for _, c := range v.Channels {
		fmt.Fprintf(&cfg, "%d %d\n", c.Type, c.Flags)
	}
	path := filepath.Join(dir, "channels")
	if err := os.WriteFile(path, []byte(cfg.String()), 0644); err != nil {
		return err
	}
	if err := os.Chmod(path, 0644); err != nil {
		return err
	}
	return (scene{Z: 1, Angle: v.Hinge, Epoch: time.Now().UnixNano()}).save(dir)
}

type TestMotion struct {
	Action     string   `json:"action"`
	Angle      *float64 `json:"angle,omitempty"`
	Direction  *int     `json:"direction,omitempty"`
	DurationMS int      `json:"durationMs,omitempty"`
}

func (a TestMotion) allowed(v virtualPlan) bool {
	if len(v.Channels) == 0 && v.Hinge == 0 {
		return false
	}
	switch a.Action {
	case "hinge":
		return v.Hinge > 0 && a.Angle != nil && *a.Angle >= 0 && *a.Angle <= v.Hinge && a.Direction == nil && a.DurationMS == 0
	case "pose":
		return (v.has(22) || v.has(27)) && a.Angle != nil && *a.Angle >= 0 && *a.Angle <= 90 && a.Direction != nil && *a.Direction >= 0 && *a.Direction < 4 && a.DurationMS == 0
	case "pickup":
		return v.has(25) && a.Angle == nil && a.Direction == nil && a.DurationMS == 0
	case "still":
		return v.has(29) && a.Angle == nil && a.Direction == nil && a.DurationMS == 0
	case "move":
		return (v.has(29) || v.has(30) || v.has(17)) && a.DurationMS >= 100 && a.DurationMS <= 30000 && a.Angle == nil && a.Direction == nil
	case "stop":
		return a.Angle == nil && a.Direction == nil && a.DurationMS == 0
	}
	return false
}

type vector [3]float64

func direction(deg float64, quarter int) vector {
	a := deg * math.Pi / 180
	q := float64(quarter) * math.Pi / 2
	return vector{math.Sin(a) * math.Sin(q), math.Sin(a) * math.Cos(q), math.Cos(a)}
}
func (a vector) unit() vector {
	n := math.Sqrt(a[0]*a[0] + a[1]*a[1] + a[2]*a[2])
	if n < 1e-6 {
		return vector{0, 0, 1}
	}
	return vector{a[0] / n, a[1] / n, a[2] / n}
}
func changed(a, b vector) bool { return a[0]*b[0]+a[1]*b[1]+a[2]*b[2] < math.Cos(35*math.Pi/180) }

type trajectory struct {
	base   vector
	window [40]vector
	cursor int
	serial int64
	still  bool
}

var trajectories = map[string]*trajectory{}

func newTrajectory(s scene) *trajectory {
	p := vector{s.X, s.Y, s.Z}
	r := &trajectory{base: p}
	for i := range r.window {
		r.window[i] = p
	}
	return r
}
func (r *trajectory) sample(p vector) bool {
	r.window[r.cursor] = p
	r.cursor = (r.cursor + 1) % len(r.window)
	var sum vector
	for _, w := range r.window {
		for j := range w {
			sum[j] += w[j]
		}
	}
	avg := sum.unit()
	if !changed(r.base, avg) {
		return false
	}
	r.base = avg
	return true
}
func (s *Service) PlayMotion(ctx context.Context, id string, a TestMotion) error {
	defer s.plocks.lock(id)()
	if err := s.requireRunning(ctx, id, true); err != nil {
		return err
	}
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil || !managed(*p) || !a.allowed(motionPlan(s.model(p.ModelID))) {
		return fmt.Errorf("%w: 动作参数错误或档案未启用", ErrInvalid)
	}
	motionLock.Lock()
	defer motionLock.Unlock()
	dir := filepath.Join(s.phoneDir(id), "motion", "scene")
	cur, err := readScene(dir)
	if err != nil {
		return err
	}
	if a.Action == "hinge" {
		cur.Angle = *a.Angle
		return cur.save(dir)
	}
	r := trajectories[dir]
	if r == nil {
		r = newTrajectory(cur)
		trajectories[dir] = r
	}
	r.serial++
	r.still = a.Action == "still"
	cur.Impulse = 0
	if err = cur.save(dir); err != nil {
		return err
	}
	if a.Action == "stop" {
		return nil
	}
	go animate(dir, cur, a, r, r.serial)
	return nil
}

// 20 Hz on the host, only during an explicitly requested trajectory.
// An old session cannot write into the next boot or replay a one-shot.
func animate(dir string, start scene, a TestMotion, r *trajectory, serial int64) {
	initial := vector{start.X, start.Y, start.Z}
	dest := initial
	q := start.Direction
	if a.Action == "pose" {
		q = *a.Direction
		dest = direction(*a.Angle, q)
	}
	if a.Action == "pickup" {
		dest = direction(72, q)
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	began := time.Now()
	significant, moving, picked := false, false, false
	for now := range tick.C {
		motionLock.Lock()
		if trajectories[dir] != r || r.serial != serial {
			motionLock.Unlock()
			return
		}
		s, err := readScene(dir)
		if err != nil || s.Epoch != start.Epoch {
			motionLock.Unlock()
			return
		}
		t := now.Sub(began).Seconds()
		done := false
		if a.Action == "still" {
			// A commanded static pose is a test input, not a guess based on inactivity.
			// Clock is monotonic. A new trajectory, a step or stop invalidates serial.
			if t < 5.2 {
				motionLock.Unlock()
				continue
			}
			r.still = false
			s.Still++
			done = true
		} else if a.Action == "move" {
			done = t >= float64(a.DurationMS)/1000
			s.Impulse = 1.6 * math.Sin(t*4*math.Pi)
			if !significant && t >= 2.0 && a.DurationMS >= 2000 {
				s.Significant++
				significant = true
			}
			if !moving && t > 5.0 && a.DurationMS > 5000 {
				s.Motion++
				moving = true
			}
		} else {
			u := math.Min(t/0.60, 1)
			var pos vector
			for i := range pos {
				pos[i] = (1-u)*initial[i] + u*dest[i]
			}
			pos = pos.unit()
			s.X, s.Y, s.Z = pos[0], pos[1], pos[2]
			if r.sample(pos) {
				s.Tilt++
			}
			if t >= 0.8 && dest[2] < 0.82 {
				s.Direction = q
			}
			if a.Action == "pickup" && !picked && t >= 0.55 {
				s.Pickup++
				picked = true
			}
			if a.Action == "pickup" && t < 0.6 {
				s.Impulse = 2 * math.Sin(t*2*math.Pi/0.6)
			} else {
				s.Impulse = 0
			}
			done = t >= 2.7
		}
		if done {
			s.Impulse = 0
		}
		err = s.save(dir)
		motionLock.Unlock()
		if done || err != nil {
			return
		}
	}
}
