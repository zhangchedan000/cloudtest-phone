package phones

import (
	"testing"
	"time"
)

func TestStoreHealthR6(t *testing.T) {
	good := "boot 1\ngoogle 19\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nfatal 0\nend"
	h := &HardwareCheck{}
	x := evalStore(good, h, nil, false)
	if x.State != "ok" {
		t.Fatal(x)
	}
	miss := evalStore(good, h, x, true)
	if miss.State != "checking" {
		t.Fatal(miss)
	}
	if evalStore(good, h, miss, true).State != "error" {
		t.Fatal("repeat")
	}
	if evalStore(good+"\npid com.android.nfc 6", h, miss, true).State != "ok" {
		t.Fatal("recover")
	}
	if evalStore(good+"\npid system_server 999", h, x, false).Restarts != 1 {
		t.Fatal("restart")
	}
	if evalStore(good+"\nevents 4 1 0", h, x, false).State != "notice" {
		t.Fatal("crash")
	}
	if evalStore("", nil, x, false).State == "ok" {
		t.Fatal("lost sample")
	}
	r := &gmsRun{health: x, since: time.Now()}
	if r.healthView(NetStatus{}, GMSInit{State: "timeout"}).State != "error" || x.State != "ok" {
		t.Fatal("snapshot")
	}
	if storeProfileGate(&Model{Validation: &StoreValidation{Blocked: []string{"bad"}}}) == nil || storeProfileGate(&Model{}) != nil {
		t.Fatal("gate")
	}
}
