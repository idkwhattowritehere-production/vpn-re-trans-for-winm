// Package installer downloads the Xray-core binary for the device ABI,
// initializes device identity and shows/edits configuration.
package installer

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"vgw/internal/config"
	"vgw/internal/netfix"
	"vgw/internal/vpn"
)

const xrayRepo = "https://api.github.com/repos/XTLS/Xray-core/releases/latest"

func Run(c *config.Config, args []string) int {
	if err := c.EnsureDirs(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	only := ""
	for i, a := range args {
		if a == "--bin" && i+1 < len(args) {
			only = args[i+1]
		}
	}
	if err := ensureDeviceIdentity(c); err != nil {
		fmt.Fprintln(os.Stderr, "device identity:", err)
		return 1
	}
	if err := c.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if only != "strongswan" && only != "none" {
		if err := InstallXray(c); err != nil {
			fmt.Fprintln(os.Stderr, "xray:", err)
			return 1
		}
	}
	fmt.Println("install complete. Далее:")
	fmt.Println("  vgw config sub <ссылка-подписки>")
	fmt.Println("  vgw config set-vpn-user <логин> <пароль>   # для Windows 10 Mobile")
	fmt.Println("  vgw vpn certgen && vgw autostart install")
	fmt.Println("  vgw gateway start")
	return 0
}

func ensureDeviceIdentity(c *config.Config) error {
	if c.Device.ID == "" {
		b := make([]byte, 16)
		if _, err := readRandom(b); err != nil {
			return err
		}
		c.Device.ID = hex.EncodeToString(b)
	}
	if c.Device.HWID == "" {
		sum := sha256.Sum256([]byte("incy_hwid_" + c.Device.ID))
		h := hex.EncodeToString(sum[:])[:32]
		c.Device.HWID = strings.ToUpper(fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32]))
	}
	if c.Device.Model == "" {
		c.Device.Model = deviceModel()
	}
	if c.Device.OSVer == "" {
		c.Device.OSVer = deviceOS()
	}
	return nil
}

func deviceModel() string {
	out, err := exec.Command("getprop", "ro.product.model").Output()
	if err == nil && len(out) > 1 {
		return strings.TrimSpace(string(out))
	}
	return "X96 Mini"
}

func deviceOS() string {
	out, err := exec.Command("getprop", "ro.build.version.release").Output()
	if err == nil && len(out) > 0 {
		return strings.TrimSpace(string(out))
	}
	return "9"
}

func InstallXray(c *config.Config) error {
	if _, err := os.Stat(c.XrayBin()); err == nil {
		fmt.Println("xray already installed:", c.XrayBin())
		return nil
	}
	fmt.Println("detecting ABI...")
	abi := detectABI()
	fmt.Println("ABI:", abi)
	assetName, ok := xrayAssetFor(abi)
	if !ok {
		return fmt.Errorf("no xray asset for ABI %s", abi)
	}
	fmt.Println("fetching latest xray release info...")
	rel, err := apiGet(xrayRepo)
	if err != nil {
		return err
	}
	var assets struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(rel, &assets); err != nil {
		return err
	}
	var zipURL, dgstURL string
	for _, a := range assets.Assets {
		if a.Name == assetName {
			zipURL = a.URL
		}
		if a.Name == assetName+".dgst" {
			dgstURL = a.URL
		}
	}
	if zipURL == "" {
		return fmt.Errorf("asset %s not found in release %s", assetName, assets.TagName)
	}
	fmt.Println("downloading", assetName, "...")
	zipData, err := httpGet(zipURL)
	if err != nil {
		return err
	}
	if dgstURL != "" {
		if d, err := httpGet(dgstURL); err == nil {
			if err := verifyDigest(d, zipData); err != nil {
				return fmt.Errorf("checksum: %w", err)
			}
			fmt.Println("checksum OK")
		}
	}
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		if f.Name == "xray" {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()
			dst := c.XrayBin()
			tmp := dst + ".tmp"
			out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0755)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, rc); err != nil {
				out.Close()
				return err
			}
			out.Close()
			if err := os.Rename(tmp, dst); err != nil {
				return err
			}
			fmt.Println("installed:", dst)
			return nil
		}
	}
	return fmt.Errorf("xray binary not found inside archive")
}

func detectABI() string {
	out, err := exec.Command("getprop", "ro.product.cpu.abi").Output()
	if err == nil {
		abi := strings.TrimSpace(string(out))
		if abi != "" {
			return abi
		}
	}
	switch runtime.GOARCH {
	case "arm64":
		return "arm64-v8a"
	case "arm":
		return "armeabi-v7a"
	case "amd64":
		return "x86_64"
	case "386":
		return "x86"
	}
	return runtime.GOARCH
}

// xrayAssetFor maps ABI -> official Xray-core release asset.
// Note: there is no Xray-android-32 release asset; the linux/arm32-v7a build
// is a static Go binary and runs on Android (Bionic) without changes.
func xrayAssetFor(abi string) (string, bool) {
	switch {
	case strings.Contains(abi, "arm64"):
		return "Xray-android-64.zip", true
	case strings.Contains(abi, "armeabi"), strings.Contains(abi, "armv7"), strings.Contains(abi, "arm"):
		return "Xray-linux-arm32-v7a.zip", true
	case strings.Contains(abi, "x86_64"), strings.Contains(abi, "amd64"):
		return "Xray-linux-64.zip", true
	case strings.Contains(abi, "x86"):
		return "Xray-linux-32.zip", true
	}
	return "", false
}

func verifyDigest(dgst []byte, data []byte) error {
	want := ""
	for _, ln := range strings.Split(string(dgst), "\n") {
		ln = strings.TrimSpace(ln)
		lower := strings.ToLower(ln)
		switch {
		case strings.HasPrefix(lower, "sha2-256=") || strings.HasPrefix(lower, "sha256="):
			want = strings.SplitN(ln, "=", 2)[1]
		case strings.HasPrefix(lower, "sha2-256 "):
			want = strings.Fields(ln)[1]
		}
		if want != "" {
			break
		}
	}
	if want == "" {
		return fmt.Errorf("no sha256 in digest file")
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != want {
		return fmt.Errorf("sha256 mismatch: got %s want %s", got[:12]+"…", want[:12]+"…")
	}
	return nil
}

func apiGet(url string) ([]byte, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	c := &http.Client{
		Timeout:   20 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: netfix.RootCAs()}},
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func httpGet(url string) ([]byte, error) {
	c := &http.Client{
		Timeout:   300 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: netfix.RootCAs()}},
	}
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d for %s", resp.StatusCode, url)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 256<<20))
}

// ---------- config helpers ----------

func ShowConfig(c *config.Config) int {
	data, _ := json.MarshalIndent(map[string]any{
		"subscriptionUrl":     redactURL(c.SubscriptionURL),
		"autoUpdateMinutes":   c.AutoUpdateMinutes,
		"selectOnUpdate":      c.SelectOnUpdate,
		"watchdogIntervalSec": c.WatchdogIntervalSec,
		"autoFallback":        c.AutoFallback,
		"vpn":                 c.VPN,
		"xray":                c.Xray,
		"device": map[string]any{
			"hwidShort":  short(c.Device.EffectiveHWID()),
			"hwidSource": hwidSource(c),
			"model":      c.Device.Model,
			"osVersion":  c.Device.OSVer,
		},
		"home": c.Home,
	}, "", "  ")
	fmt.Println(string(data))
	return 0
}

func redactURL(u string) string {
	if u == "" {
		return "(not set)"
	}
	if i := strings.Index(u, "?"); i > 0 {
		return u[:i] + "?<redacted>"
	}
	return u
}

func hwidSource(c *config.Config) string {
	if c.Device.HwidOverride != "" {
		return "manual"
	}
	return "auto"
}

func short(h string) string {
	if len(h) >= 8 {
		return h[:8]
	}
	return h
}

func SetKey(c *config.Config, key, val string) int {
	switch key {
	case "autoUpdateMinutes":
		var n int
		fmt.Sscanf(val, "%d", &n)
		c.AutoUpdateMinutes = n
	case "watchdogIntervalSec":
		var n int
		fmt.Sscanf(val, "%d", &n)
		c.WatchdogIntervalSec = n
	case "autoFallback":
		c.AutoFallback = val == "true" || val == "1"
	case "selectOnUpdate":
		c.SelectOnUpdate = val
	case "region":
		c.RegionPreference = val
	case "tproxy":
		c.Xray.TProxyMode = val
	case "model":
		c.Device.Model = val
	case "osVersion":
		c.Device.OSVer = val
	case "locale":
		c.Device.Locale = val
	case "clientVersion":
		c.Device.ClVer = val
	default:
		fmt.Fprintln(os.Stderr, "unknown key:", key)
		return 2
	}
	if err := c.Save(); err != nil {
		return 1
	}
	fmt.Println("saved")
	return 0
}

// EnsureDeviceIdentity generates and persists the gateway HWID identity.
func EnsureDeviceIdentity(c *config.Config) error { return ensureDeviceIdentity(c) }

// CertGen generates the CA/server certificates for IKEv2.
func CertGen(c *config.Config) int {
	v := vpn.New(c)
	lanIP := detectLan()
	if err := v.GeneratePKI(lanIP); err != nil {
		fmt.Fprintln(os.Stderr, "certgen:", err)
		return 1
	}
	fmt.Println("сертификаты созданы:")
	fmt.Println("  CA (установить на телефон):", filepath.Join(c.PKIDir(), "ca.crt"))
	fmt.Println("  серверный:", filepath.Join(c.PKIDir(), "server.crt"))
	fmt.Println("инструкция: docs/WINDOWS10MOBILE.md")
	return 0
}

func detectLan() string {
	out, err := exec.Command("sh", "-c", "ip -o addr show scope global").Output()
	if err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			if strings.Contains(ln, "inet ") {
				f := strings.Fields(ln)
				for i, w := range f {
					if w == "inet" && i+1 < len(f) {
						return strings.Split(f[i+1], "/")[0]
					}
				}
			}
		}
	}
	return ""
}

func readRandom(b []byte) (int, error) { return rand.Read(b) }
