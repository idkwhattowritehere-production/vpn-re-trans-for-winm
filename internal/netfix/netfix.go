// Package netfix adapts pure-Go networking to Android, where /etc/resolv.conf
// and /etc/ssl/certs do not exist (relevant for linux/arm builds running under
// Bionic and for GOOS=android binaries on unusual firmwares).
package netfix

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	mu       sync.Once
	fallback = []string{"1.1.1.1:53", "8.8.8.8:53", "9.9.9.9:53"}
)

// Setup installs a Go-native DNS resolver when /etc/resolv.conf is missing
// (Android). Safe to call multiple times; call early in main.
func Setup() {
	mu.Do(func() {
		if _, err := os.Stat("/etc/resolv.conf"); err == nil {
			return
		}
		net.DefaultResolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				var lastErr error
				for _, server := range fallback {
					d := net.Dialer{Timeout: 5 * time.Second}
					conn, err := d.DialContext(ctx, network, server)
					if err == nil {
						return conn, nil
					}
					lastErr = err
				}
				return nil, lastErr
			},
		}
	})
}

var androidCertDirs = []string{
	"/system/etc/security/cacerts",
	"/apex/com.android.conscrypt/cacerts",
}

// RootCAs returns a cert pool combining the system pool (when loadable) with
// every certificate found in the Android trust stores. nil means "use
// Go defaults".
func RootCAs() *x509.CertPool {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	added := 0
	for _, dir := range androidCertDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			if addCerts(pool, data) {
				added++
			}
		}
	}
	if added == 0 {
		return nil
	}
	return pool
}

func addCerts(pool *x509.CertPool, data []byte) bool {
	ok := false
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if c, err := x509.ParseCertificate(block.Bytes); err == nil {
			pool.AddCert(c)
			ok = true
		}
	}
	if !ok {
		if c, err := x509.ParseCertificate(data); err == nil {
			pool.AddCert(c)
			ok = true
		}
	}
	return ok
}

// Describe returns a short human-readable state for doctor output.
func Describe() string {
	var parts []string
	if _, err := os.Stat("/etc/resolv.conf"); err == nil {
		parts = append(parts, "dns: system resolv.conf")
	} else {
		parts = append(parts, fmt.Sprintf("dns: built-in fallback (%s)", strings.Join(fallback, ", ")))
	}
	n := 0
	for _, dir := range androidCertDirs {
		if entries, err := os.ReadDir(dir); err == nil {
			n += len(entries)
		}
	}
	if n > 0 {
		parts = append(parts, fmt.Sprintf("certs: %d from Android trust store", n))
	} else {
		parts = append(parts, "certs: system defaults")
	}
	return strings.Join(parts, "; ")
}
