package control

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"vgw/internal/config"
)

func TestServeAndCall(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Home = dir
	sock := filepath.Join(dir, "control.sock")

	handler := func(method string, params json.RawMessage) (any, error) {
		switch method {
		case "status":
			return map[string]any{"vlessState": "CONNECTED"}, nil
		case "select":
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			return nil, nil
		case "boom":
			return nil, context.DeadlineExceeded
		}
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Serve(ctx, sock, handler)
	time.Sleep(100 * time.Millisecond)

	c := &Client{sock: sock}
	st, err := c.Status(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if st["vlessState"] != "CONNECTED" {
		t.Fatalf("%v", st)
	}
	if err := c.Select("abc"); err != nil {
		t.Fatal(err)
	}
	if err := c.call("boom", nil, time.Second, nil); err == nil {
		t.Fatal("expected error")
	}
}
