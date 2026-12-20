package phones

import (
	"testing"
	"time"
)

func TestBootWifiRetry(t *testing.T) {
	n := NetStatus{Revision: 1, Error: "等待默认网络"}
	w := wifiRecovery{enabled: true}
	for i, second := range []int{1, 12, 13, 24, 36, 48} {
		if w.due(n, time.Duration(second)*time.Second) != (i == 1 || i == 3) {
			t.Fatal(second)
		}
	}
	for _, stop := range []NetStatus{{OK: true, Revision: 1}, {Revision: 2}} {
		w = wifiRecovery{enabled: true}
		w.due(stop, 0)
		if w.due(n, 13*time.Second) || w.due(n, 30*time.Second) {
			t.Fatal(stop)
		}
	}
	if !wifiDisconnected("Wifi is enabled\nWifi is not connected\n") {
		t.Fatal("missed disconnect")
	}
	for _, status := range []string{"", "Wifi is disabled\nWifi is not connected", "Wifi is enabled\nWifi is connected to Home"} {
		if wifiDisconnected(status) {
			t.Fatal(status)
		}
	}
}
