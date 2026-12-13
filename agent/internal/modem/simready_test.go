package modem

import (
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// #263：SIM 没就绪时回「SIM 忙」，就绪后主动报一次 +CFUN: 0 让 RIL 重新取卡。
func TestSIMBusyThenReadyNotifies(t *testing.T) {
	var ready bool
	var mu sync.Mutex
	old := SIMReady
	SIMReady = func() bool { mu.Lock(); defer mu.Unlock(); return ready }
	defer func() { SIMReady = old }()

	out := &syncBuf{}
	m := New(Spec{IMEI: "350000000000001"}, out)
	pr, pw := io.Pipe()
	go m.Serve(pr)
	_, _ = io.WriteString(pw, "AT+CPIN?\r")
	time.Sleep(200 * time.Millisecond)
	if !strings.Contains(out.String(), "+CME ERROR: 14") {
		t.Fatalf("没就绪应回 SIM 忙，实际：%q", out.String())
	}
	mu.Lock()
	ready = true
	mu.Unlock()
	time.Sleep(1500 * time.Millisecond)
	if !strings.Contains(out.String(), "+CFUN: 0") {
		t.Fatalf("就绪后应主动报 +CFUN: 0，实际：%q", out.String())
	}
	_, _ = io.WriteString(pw, "AT+CPIN?\r")
	time.Sleep(200 * time.Millisecond)
	if !strings.Contains(out.String(), "+CPIN: READY") {
		t.Fatalf("就绪后应回 READY，实际：%q", out.String())
	}
	pw.Close()
}
