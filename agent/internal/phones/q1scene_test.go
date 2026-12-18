package phones

import "testing"

func TestQ1SceneProfile(t *testing.T) {
	m := &Model{Sensors: []SensorInfo{{Type: 17}, {Type: 22}, {Type: 25}, {Type: 27, Flags: 3}, {Type: 27, Flags: 2}, {Type: 27, Flags: 2}, {Type: 30, Flags: 5}, {Type: 30, Flags: 4}, {Type: 36, MaxRange: 180}}}
	v := motionPlan(m)
	if len(v.Channels) != 7 || v.has(18) || v.has(19) || !v.has(36) || v.Hinge != 180 || len(v.Notes) < 3 {
		t.Fatal(v)
	}
	if len(motionPlan(nil).Channels) != 0 || motionPlan(&Model{Features: []string{"android.hardware.sensor.hinge_angle"}}).has(36) {
		t.Fatal("missing inventory")
	}
	a := 180.0
	cmd := TestMotion{Action: "hinge", Angle: &a}
	if !cmd.allowed(v) {
		t.Fatal(cmd)
	}
	a = 181
	if cmd.allowed(v) {
		t.Fatal("hinge boundary")
	}
	if (TestMotion{Action: "move", DurationMS: 99999}).allowed(v) {
		t.Fatal("motion boundary")
	}
	d := t.TempDir()
	if err := initScene(d, v); err != nil {
		t.Fatal(err)
	}
	s, e := readScene(d)
	if e != nil || s.Angle != 180 || s.Z != 1 {
		t.Fatal(s, e)
	}
	r := newTrajectory(s)
	for i := 0; i < 60; i++ {
		if r.sample(direction(30, 0)) {
			t.Fatal("small tilt")
		}
	}
	cnt := 0
	for i := 0; i < 60; i++ {
		if r.sample(direction(40, 0)) {
			cnt++
		}
	}
	if cnt != 1 {
		t.Fatal("large tilt", cnt)
	}
}

func TestQ1CheckVariants(t *testing.T) {
	p := motionPlan(&Model{Sensors: []SensorInfo{{Type: 27, Flags: 2}, {Type: 27, Flags: 3}}})
	a := "0x1) Q1 Virtual device_orientation | Q1 Test Lab | type: android.sensor.device_orientation(27) | perm: n/a | flags: 0x00000002\n"
	b := "0x2) Q1 Virtual device_orientation Wakeup | Q1 Test Lab | type: android.sensor.device_orientation(27) | perm: n/a | flags: 0x00000003\n"
	if len(checkMotionChannels(p, a+b)) != 0 || len(checkMotionChannels(p, a)) != 1 || len(checkMotionChannels(p, a+a)) != 2 {
		t.Fatal("variant audit")
	}
}
