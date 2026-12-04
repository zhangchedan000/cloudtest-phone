package selfupdate

import "testing"

func TestHealthURL(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0:8099":   "http://127.0.0.1:8099/api/health",
		":8099":          "http://127.0.0.1:8099/api/health",
		"127.0.0.1:9000": "http://127.0.0.1:9000/api/health",
		"[::]:8099":      "http://127.0.0.1:8099/api/health",
		"[::1]:8099":     "http://[::1]:8099/api/health",
		"bad":            "http://127.0.0.1:8099/api/health",
	} {
		if got := HealthURL(in); got != want {
			t.Errorf("HealthURL(%q) = %q，应为 %q", in, got, want)
		}
	}
}

func TestCheckBase(t *testing.T) {
	for base, ok := range map[string]bool{
		"https://raw.githubusercontent.com/x/y/main": true,
		"http://127.0.0.1:8000":                      true,
		"http://example.com/mirror":                  false,
		"ftp://example.com":                          false,
	} {
		if err := checkBase(base); (err == nil) != ok {
			t.Errorf("checkBase(%q) err=%v，应 ok=%v", base, err, ok)
		}
	}
}
