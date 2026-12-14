package sub

import (
	"encoding/base64"
	"strings"
	"testing"
)

const vless1 = "vless://uuid-1111@de1.example.com:443?security=reality&encryption=none&pbk=PUBKEY&sni=www.microsoft.com&sid=ab12&fp=chrome&flow=xtls-rprx-vision&type=tcp#%F0%9F%87%A9%F0%9F%87%AA%20Germany%20%2F%20Frankfurt"
const vless2 = "vless://uuid-2222@nl1.example.com:443?security=tls&type=ws&path=%2Fws&host=nl1.example.com#Netherlands-1"
const vmess1 = "vmess://" + "eyJhZGQiOiJmaTEuZXhhbXBsZS5jb20iLCJwb3J0IjoiNDQzIiwiaWQiOiJ1dWlkLTMzMzMiLCJuZXQiOiJ3cyIsInRscyI6InRscyIsInBzIjoiRmlubGFuZCIsInBhdGgiOiIvdm1lc3MifQ=="

func TestParseBase64List(t *testing.T) {
	body := base64.StdEncoding.EncodeToString([]byte(vless1 + "\n" + vless2 + "\n" + vmess1))
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Nodes) != 3 {
		t.Fatalf("want 3 nodes, got %d", len(s.Nodes))
	}
	n := s.Nodes[0]
	if n.Proto != "vless" || n.Host != "de1.example.com" || n.Port != 443 {
		t.Fatalf("bad node: %+v", n)
	}
	if n.Security != "reality" || n.Pbk != "PUBKEY" || n.Flow != "xtls-rprx-vision" {
		t.Fatalf("reality params lost: %+v", n)
	}
	if n.Region != "Германия" {
		t.Fatalf("region: %q", n.Region)
	}
	if n.City != "Frankfurt" {
		t.Fatalf("city: %q", n.City)
	}
	if s.Nodes[1].Network != "ws" || s.Nodes[1].WsPath != "/ws" {
		t.Fatalf("ws params: %+v", s.Nodes[1])
	}
}

func TestParseURLSafeBase64(t *testing.T) {
	body := base64.RawURLEncoding.EncodeToString([]byte(vless1))
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Nodes) != 1 {
		t.Fatalf("want 1 node, got %d", len(s.Nodes))
	}
}

func TestParseMixedWithMeta(t *testing.T) {
	body := vless1 + "\n#profile-title: base64:" + base64.StdEncoding.EncodeToString([]byte("Тест")) + "\n#profile-update-interval: 12\n#announce: обслуживание\n://autorouting/onadd/https://x/y.json\n"
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Nodes) != 1 {
		t.Fatalf("nodes: %d", len(s.Nodes))
	}
	if s.Title != "Тест" {
		t.Fatalf("title: %q", s.Title)
	}
	if s.UpdateInterval != 12 {
		t.Fatalf("interval: %d", s.UpdateInterval)
	}
	if s.Announce != "обслуживание" {
		t.Fatalf("announce: %q", s.Announce)
	}
}

func TestParseFullXrayJSON(t *testing.T) {
	cfg := `{
	  "inbounds": [],
	  "outbounds": [
	    {"tag":"DE","protocol":"vless","settings":{"vnext":[{"address":"x.example.com","port":443,"users":[{"id":"u1","flow":"xtls-rprx-vision"}]}]},
	     "streamSettings":{"network":"tcp","security":"reality","realitySettings":{"serverName":"a.b","publicKey":"PK","shortId":"01","fingerprint":"chrome"}}}
	  ]
	}`
	s, err := Parse([]byte("[" + cfg + "]"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Nodes) != 1 {
		t.Fatalf("nodes: %d", len(s.Nodes))
	}
	n := s.Nodes[0]
	if n.Security != "reality" || n.Pbk != "PK" || n.Sid != "01" || n.Flow != "xtls-rprx-vision" {
		t.Fatalf("reality lost: %+v", n)
	}
}

func TestParseUnsupportedSkippedWithWarning(t *testing.T) {
	body := vless1 + "\nssr://abcdefgh\nhysteria2://x@y:1#z\n"
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Nodes) != 1 {
		t.Fatalf("nodes: %d", len(s.Nodes))
	}
	if len(s.Warnings) < 2 {
		t.Fatalf("want warnings, got %v", s.Warnings)
	}
}

func TestParseUserinfo(t *testing.T) {
	ui := parseUserinfo("upload=1000; download=2000; total=10000; expire=32000000001")
	if ui.Upload != 1000 || ui.Download != 2000 || ui.Total != 10000 {
		t.Fatalf("%+v", ui)
	}
	if ui.Expire != 32000000 {
		t.Fatalf("expire ms->s: %d", ui.Expire)
	}
}

func TestNoFullLinksInStoredSnapshot(t *testing.T) {
	s, err := Parse([]byte(vless1))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := s.ToJSON()
	if strings.Contains(string(data), "vless://") {
		t.Fatal("raw share link leaked into stored snapshot")
	}
	if strings.Contains(string(data), s.Nodes[0].Link) && s.Nodes[0].Link != "" {
		t.Fatal("link leaked")
	}
}
