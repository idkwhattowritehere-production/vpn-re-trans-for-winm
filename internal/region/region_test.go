package region

import "testing"

func TestDetectRegionByFlag(t *testing.T) {
	if got := DetectRegion("\U0001F1E9\U0001F1EA Germany / Frankfurt"); got != "Германия" {
		t.Fatalf("got %q", got)
	}
}

func TestDetectRegionByWord(t *testing.T) {
	for in, want := range map[string]string{
		"Finland #1":       "Финляндия",
		"Нидерланды 2":     "Нидерланды",
		"PL Warsaw":        "Польша",
		"US | New York":    "США",
		"[DE] Frankfurt-1": "Германия",
		"_random_vds_":     "",
	} {
		if got := DetectRegion(in); got != want {
			t.Fatalf("DetectRegion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFlagRoundtrip(t *testing.T) {
	f := Flag("Германия")
	if f == "" {
		t.Fatal("no flag")
	}
	if DetectRegion(f+" Germany") != "Германия" {
		t.Fatal("flag not detected back")
	}
}
