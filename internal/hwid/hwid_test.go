package hwid

import (
	"regexp"
	"testing"
)

var uuidRe = regexp.MustCompile(`^[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}$`)

func TestFromDeviceIDFormat(t *testing.T) {
	h := FromDeviceID("abc123")
	if !uuidRe.MatchString(h) {
		t.Fatalf("bad hwid format: %q", h)
	}
	if FromDeviceID("abc123") != h {
		t.Fatal("not deterministic")
	}
	if FromDeviceID("other") == h {
		t.Fatal("collision")
	}
}

func TestDeriveAndroidMatchesDoc(t *testing.T) {
	// Doc algorithm: deviceId = SHA256("androidId|manufacturer|model|brand|device|product|board|hardware")
	got := DeriveAndroid("id", "samsung", "SM-A245F", "samsung", "a24", "a24xxx", "exynos", "exynos2400")
	if len(got) != 64 {
		t.Fatalf("deviceId length: %d", len(got))
	}
	h := FromDeviceID(got)
	if !uuidRe.MatchString(h) {
		t.Fatalf("bad hwid: %q", h)
	}
}

func TestShort(t *testing.T) {
	if Short("270DD26E-160D") != "270DD26E" {
		t.Fatal("short")
	}
}
