// Package logx provides a small logger that never emits secrets: UUIDs,
// subscription URLs and query tokens are redacted before writing.
package logx

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"vgw/internal/config"
)

var (
	mu   sync.Mutex
	out  io.Writer = os.Stderr
	file *os.File

	uuidRe   = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	b64keyRe = regexp.MustCompile(`\b[A-Za-z0-9+/=_-]{40,}\b`)
	urlQRe   = regexp.MustCompile(`\?[^#\s]*`)
	schemeRe = regexp.MustCompile(`(vless|vmess|trojan|ss|socks5?|https?)://[^\s/@]+@`)
)

// Redact removes secrets from a single log line.
func Redact(s string) string {
	s = urlQRe.ReplaceAllString(s, "?<redacted>")
	s = schemeRe.ReplaceAllString(s, "$1://<redacted>@")
	s = uuidRe.ReplaceAllString(s, "<uuid>")
	// Long base64-like tokens (uuids already gone) — likely keys/links.
	if strings.Contains(s, "://") {
		s = b64keyRe.ReplaceAllStringFunc(s, func(m string) string {
			if len(m) > 48 {
				return "<token>"
			}
			return m
		})
	}
	return s
}

func SetFile(path string) error {
	mu.Lock()
	defer mu.Unlock()
	if file != nil {
		file.Close()
		file = nil
		out = os.Stderr
	}
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	file = f
	out = io.MultiWriter(os.Stderr, f)
	return nil
}

func Close() {
	mu.Lock()
	defer mu.Unlock()
	if file != nil {
		file.Close()
		file = nil
		out = os.Stderr
	}
}

func logf(level, format string, args ...any) {
	mu.Lock()
	w := out
	mu.Unlock()
	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("%s %s %s", time.Now().Format("2006-01-02T15:04:05"), level, Redact(msg))
	mu.Lock()
	fmt.Fprintln(w, line)
	mu.Unlock()
}

func Debugf(f string, a ...any) { logf("DBG", f, a...) }
func Infof(f string, a ...any)  { logf("INF", f, a...) }
func Warnf(f string, a ...any)  { logf("WRN", f, a...) }
func Errorf(f string, a ...any) { logf("ERR", f, a...) }

// Fatalf logs and exits (daemon context only).
func Fatalf(f string, a ...any) {
	logf("ERR", f, a...)
	os.Exit(1)
}

// Ensure home dirs so SetFile works early.
func EnsureHome() {
	c, err := config.Load()
	if err == nil {
		_ = os.MkdirAll(c.LogDir(), 0700)
	}
}
