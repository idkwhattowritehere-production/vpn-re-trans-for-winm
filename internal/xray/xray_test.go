package xray

import (
	"encoding/json"
	"os"
	"testing"

	"vgw/internal/config"
	"vgw/internal/sub"
)

func TestBuildConfigVLESSReality(t *testing.T) {
	dir := t.TempDir()
	c := config.Default()
	c.Home = dir
	os.MkdirAll(c.RunDir(), 0700)
	m := New(c)
	n := sub.Node{
		Proto: "vless", Host: "de1.example.com", Port: 443, UUID: "u-1",
		Security: "reality", Network: "tcp", SNI: "www.microsoft.com",
		Pbk: "PK", Sid: "01", Fp: "chrome", Flow: "xtls-rprx-vision",
	}
	data, err := m.BuildConfig(n)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Inbounds []struct {
			Tag  string `json:"tag"`
			Port int    `json:"port"`
		} `json:"inbounds"`
		Outbounds []struct {
			Tag      string `json:"tag"`
			Protocol string `json:"protocol"`
		} `json:"outbounds"`
		Routing struct {
			Rules []struct {
				InboundTag  []string `json:"inboundTag"`
				OutboundTag string   `json:"outboundTag"`
			} `json:"rules"`
		} `json:"routing"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	tags := map[string]bool{}
	for _, in := range cfg.Inbounds {
		tags[in.Tag] = true
	}
	for _, want := range []string{"tcp-in", "udp-in", "dns-in", "socks-in", "api"} {
		if !tags[want] {
			t.Fatalf("missing inbound %s; got %v", want, tags)
		}
	}
	if len(cfg.Outbounds) == 0 || cfg.Outbounds[0].Protocol != "vless" {
		t.Fatalf("bad outbounds: %+v", cfg.Outbounds)
	}
	if len(cfg.Routing.Rules) == 0 || cfg.Routing.Rules[0].OutboundTag != "api" {
		t.Fatalf("api routing rule missing")
	}
}

func TestBuildConfigWebSocket(t *testing.T) {
	dir := t.TempDir()
	c := config.Default()
	c.Home = dir
	os.MkdirAll(c.RunDir(), 0700)
	m := New(c)
	n := sub.Node{
		Proto: "vless", Host: "nl1.example.com", Port: 443, UUID: "u-2",
		Security: "tls", Network: "ws", WsPath: "/ws", WsHost: "nl1.example.com",
	}
	data, err := m.BuildConfig(n)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) {
		t.Fatal("invalid json")
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
}

func TestStreamSettingsGRPC(t *testing.T) {
	st := streamSettings(sub.Node{Proto: "vless", Host: "x", Port: 443, Network: "grpc", GrpcSvc: "srv", Security: "tls", SNI: "x.com"})
	g := st["grpcSettings"].(map[string]any)
	if g["serviceName"] != "srv" {
		t.Fatalf("%v", g)
	}
	if st["security"] != "tls" {
		t.Fatalf("%v", st)
	}
}
