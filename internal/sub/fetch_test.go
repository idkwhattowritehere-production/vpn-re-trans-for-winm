package sub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"vgw/internal/config"
)

func TestIncyHeadersUseHwidOverride(t *testing.T) {
	var gotXHwid, gotDeviceID, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXHwid = r.Header.Get("x-hwid")
		gotDeviceID = r.Header.Get("X-Device-ID")
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(vless1))
	}))
	defer srv.Close()

	dev := config.DeviceConfig{
		Client: "INCY", ClVer: "4.0.3", Locale: "ru", SendHWID: true,
		HWID:         "270DD26E-160D-4257-B8AC-654800E12F24",
		HwidOverride: "39DA3CB6-89A5-300C-1494-EDBB0F5F27F6",
	}
	f := NewFetcher(dev)
	_, err := f.Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if gotXHwid != "39DA3CB6-89A5-300C-1494-EDBB0F5F27F6" || gotDeviceID != gotXHwid {
		t.Fatalf("override not used: x-hwid=%q X-Device-ID=%q", gotXHwid, gotDeviceID)
	}
	if gotUA != "INCY/4.0.3/Android" {
		t.Fatalf("bad UA: %q", gotUA)
	}
}

func TestIncyHeadersGeneratedHwid(t *testing.T) {
	var gotXHwid string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXHwid = r.Header.Get("x-hwid")
		_, _ = w.Write([]byte(vless1))
	}))
	defer srv.Close()

	dev := config.DeviceConfig{
		Client: "INCY", ClVer: "4.0.3", Locale: "ru", SendHWID: true,
		HWID: "270DD26E-160D-4257-B8AC-654800E12F24",
	}
	f := NewFetcher(dev)
	if _, err := f.Fetch(context.Background(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if gotXHwid != "270DD26E-160D-4257-B8AC-654800E12F24" {
		t.Fatalf("generated hwid not used: %q", gotXHwid)
	}
}
