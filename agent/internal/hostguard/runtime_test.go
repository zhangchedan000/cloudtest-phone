package hostguard

import "testing"

func TestRuntimeKptr(t *testing.T) {
	old := strictAfterBinder
	defer func() { strictAfterBinder = old }()
	for _, c := range []struct {
		mode, cur string
		ready     bool
		want      string
	}{
		{"off", "2", true, "1"}, {"on", "1", false, "1"}, {"on", "1", true, "2"},
		{"on", "2", false, "2"}, {"on", "2", true, "2"}, {"on", "3", true, "3"}, {"on", "4", true, "4"},
	} {
		strictAfterBinder = c.mode
		if target("kernel.kptr_restrict", c.cur, c.ready) != c.want || target("vm.watermark_scale_factor", "26", c.ready) != "10" || Wanted["kernel.kptr_restrict"] != "1" {
			t.Fatal(c)
		}
	}
}
