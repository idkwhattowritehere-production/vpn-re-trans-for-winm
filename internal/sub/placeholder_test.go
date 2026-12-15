package sub

import "testing"

const placeholderBody = `#profile-title: test
vless://uuid-1@example-1.test:443?security=tls&type=tcp#%F0%9F%87%A9%F0%9F%87%AA%20Germany%20%2F%20Berlin
vless://stub@0.0.0.0:1?security=tls&type=tcp#Stub
`

func TestPlaceholderNodesFiltered(t *testing.T) {
	s, err := Parse([]byte(placeholderBody))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(s.Nodes) != 1 {
		t.Fatalf("want 1 real node, got %d", len(s.Nodes))
	}
	if s.Nodes[0].Host != "example-1.test" {
		t.Fatalf("unexpected host %q", s.Nodes[0].Host)
	}
	if len(s.Warnings) == 0 {
		t.Fatal("expected a placeholder warning")
	}
}

func TestAllPlaceholdersRejected(t *testing.T) {
	body := "vless://stub@0.0.0.0:1?security=tls&type=tcp#Stub\n"
	if _, err := Parse([]byte(body)); err == nil {
		t.Fatal("expected error for all-placeholder body")
	}
}

func TestJSONNodesGetStableID(t *testing.T) {
	body := `[{"outbounds":[{"tag":"de-1","protocol":"vless","settings":{"vnext":[{"address":"example-2.test","port":443,"users":[{"id":"uuid-2","encryption":"none"}]}]},"streamSettings":{"network":"tcp","security":"tls","tlsSettings":{"serverName":"example-2.test"}}}]}]`
	s, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(s.Nodes) != 1 {
		t.Fatalf("want 1 node, got %d", len(s.Nodes))
	}
	id := s.Nodes[0].ID
	if len(id) != 16 || id == "e3b0c44298fc1c14" {
		t.Fatalf("node ID must be a non-empty hash, got %q", id)
	}
}
