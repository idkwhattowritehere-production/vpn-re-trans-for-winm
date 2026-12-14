package logx

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://s.elix.lol/sub/abc123?token=SECRETXYZ&u=1", "https://s.elix.lol/sub/abc123?<redacted>"},
		{"connect vless://8f2c1a2b-1234-5678-9abc-def012345678@host:443", "connect vless://<redacted>@host:443"},
		{"user uuid 270DD26E-160D-4257-B8AC-654800E12F24 ok", "user uuid <uuid> ok"},
	}
	for _, c := range cases {
		if got := Redact(c.in); got != c.want {
			t.Fatalf("Redact(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRedactKeepsNormalText(t *testing.T) {
	s := "xray started node=Germany 42ms"
	if Redact(s) != s {
		t.Fatal("normal text modified")
	}
}

func TestRedactLongToken(t *testing.T) {
	in := "https://s.elix.lol/" + strings.Repeat("a", 60)
	if !strings.Contains(Redact(in), "<token>") {
		t.Fatal("long token not redacted")
	}
}
