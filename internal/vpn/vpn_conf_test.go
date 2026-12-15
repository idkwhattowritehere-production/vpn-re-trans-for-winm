package vpn

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vgw/internal/config"
)

func TestStrongswanConfSyntax(t *testing.T) {
	dir := t.TempDir()
	c := config.Default()
	c.Home = dir
	m := New(c)
	if err := m.WriteConfigs("10.8.0.1"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(c.SwDir(), "strongswan.conf"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if strings.Contains(s, filepath.Join(c.LogDir(), "charon.log")+" {") {
		t.Fatalf("filelog section must use charon { path = ... }, not the raw path as section name:\n%s", s)
	}
	if strings.Contains(s, "include ") {
		t.Fatalf("no include directives expected:\n%s", s)
	}
	for _, want := range []string{"filelog {", "charon {", "path = " + c.CharonLog(), "socket = unix://" + filepath.Join(c.RunDir(), "charon.vici")} {
		if !strings.Contains(s, want) {
			t.Fatalf("strongswan.conf missing %q:\n%s", want, s)
		}
	}
}
