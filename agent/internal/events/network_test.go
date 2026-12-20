package events

import "testing"

func TestNetworkDecisions(t *testing.T) {
	for i := 0; i < 26; i++ {
		msg := "GMS network x run=boot revision=2 node=failed streak=1"
		if i >= 24 {
			msg = "断网自动待机：x 节点与手机内双目标均失败，已待机"
		}
		e := runtimeEvent("gmsfreeze.go", msg)
		if e.Level != LevelInfo || (i < 24 && (e.Action != "probe" || e.Run != "boot" || e.Revision != "2")) || (i >= 24 && e.Action != "pause") {
			t.Fatal(e)
		}
	}
	if runtimeEvent("gmsfreeze.go", "GMS network x pause failed: failure").Level != LevelError {
		t.Fatal("pause")
	}
}
