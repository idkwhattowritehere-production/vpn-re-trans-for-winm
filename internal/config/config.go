// Package config holds all runtime configuration and on-device paths.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	AppName    = "vgw"
	AppTitle   = "VLESS Gateway"
	AppVersion = "1.0.0"

	// DefaultHome is the on-device base directory (rooted Android).
	DefaultHome = "/data/adb/vless-gateway"

	// INCY compatibility profile (documented at https://docs.incy.cc/subscription-format/).
	IncyClient  = "INCY"
	IncyVersion = "4.0.3"
)

type VPNUser struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

type VPNConfig struct {
	Enabled    bool      `json:"enabled"`
	Subnet     string    `json:"subnet"`
	ServerPort int       `json:"serverPort"`
	MTU        int       `json:"mtu"`
	ServerName string    `json:"serverName"`
	Users      []VPNUser `json:"users"`
}

type XrayConfig struct {
	BinPath    string `json:"binPath"`
	APIPort    int    `json:"apiPort"`
	SocksPort  int    `json:"socksPort"`
	TCPPort    int    `json:"tcpRedirectPort"`
	UDPPort    int    `json:"udpProxyPort"`
	DNSPort    int    `json:"dnsPort"`
	TProxyMode string `json:"tproxyMode"` // auto | on | off
}

type DeviceConfig struct {
	ID           string `json:"id"`
	HwidOverride string `json:"hwidOverride,omitempty"`
	HWID         string `json:"hwid"`
	Model        string `json:"model"`
	OSVer        string `json:"osVersion"`
	Client       string `json:"client"`
	ClVer        string `json:"clientVersion"`
	Locale       string `json:"locale"`
	SendHWID     bool   `json:"sendHwid"`
}

// EffectiveHWID returns the manually specified HWID when set, otherwise the
// auto-generated one.
func (d *DeviceConfig) EffectiveHWID() string {
	if d.HwidOverride != "" {
		return d.HwidOverride
	}
	return d.HWID
}

type Config struct {
	Home                string       `json:"-"`
	SubscriptionURL     string       `json:"subscriptionUrl"`
	AutoUpdateMinutes   int          `json:"autoUpdateMinutes"`
	SelectOnUpdate      string       `json:"selectOnUpdate"` // keep | best
	WatchdogIntervalSec int          `json:"watchdogIntervalSec"`
	AutoFallback        bool         `json:"autoFallback"`
	RegionPreference    string       `json:"regionPreference"`
	LogLevel            string       `json:"logLevel"`
	VPN                 VPNConfig    `json:"vpn"`
	Xray                XrayConfig   `json:"xray"`
	Device              DeviceConfig `json:"device"`
}

func Home() string {
	if h := os.Getenv("VGW_HOME"); h != "" {
		return h
	}
	return DefaultHome
}

func Default() *Config {
	return &Config{
		SubscriptionURL:     "",
		AutoUpdateMinutes:   360,
		SelectOnUpdate:      "keep",
		WatchdogIntervalSec: 20,
		AutoFallback:        true,
		RegionPreference:    "",
		LogLevel:            "info",
		VPN: VPNConfig{
			Enabled:    true,
			Subnet:     "10.8.0.0/24",
			ServerPort: 500,
			MTU:        1400,
			ServerName: "vless-gateway",
			Users:      nil,
		},
		Xray: XrayConfig{
			BinPath:    "",
			APIPort:    15490,
			SocksPort:  1080,
			TCPPort:    15001,
			UDPPort:    15002,
			DNSPort:    53,
			TProxyMode: "auto",
		},
		Device: DeviceConfig{
			Client:   IncyClient,
			ClVer:    IncyVersion,
			Locale:   "ru",
			SendHWID: true,
		},
	}
}

func (c *Config) File() string       { return filepath.Join(c.Home, "config.json") }
func (c *Config) BinDir() string     { return filepath.Join(c.Home, "bin") }
func (c *Config) RunDir() string     { return filepath.Join(c.Home, "run") }
func (c *Config) LogDir() string     { return filepath.Join(c.Home, "logs") }
func (c *Config) DataDir() string    { return filepath.Join(c.Home, "data") }
func (c *Config) SwDir() string      { return filepath.Join(c.Home, "swanctl") }
func (c *Config) PKIDir() string     { return filepath.Join(c.Home, "pki") }
func (c *Config) StateFile() string  { return filepath.Join(c.DataDir(), "state.json") }
func (c *Config) SubFile() string    { return filepath.Join(c.DataDir(), "subscription.json") }
func (c *Config) SubRawFile() string { return filepath.Join(c.DataDir(), "subscription.raw") }
func (c *Config) XrayBin() string {
	if c.Xray.BinPath != "" {
		return c.Xray.BinPath
	}
	return filepath.Join(c.BinDir(), "xray")
}
func (c *Config) CharonBin() string {
	if p := os.Getenv("VGW_CHARON"); p != "" {
		return p
	}
	candidates := []string{
		filepath.Join(c.BinDir(), "charon"),
		"/data/data/com.termux/files/usr/sbin/charon",
		"/usr/sbin/charon",
		"/usr/lib/ipsec/charon",
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return filepath.Join(c.BinDir(), "charon")
}
func (c *Config) SwanctlBin() string {
	if p := os.Getenv("VGW_SWANCTL"); p != "" {
		return p
	}
	dir := filepath.Dir(c.CharonBin())
	cand := []string{filepath.Join(dir, "swanctl"), "/data/data/com.termux/files/usr/bin/swanctl", "/usr/sbin/swanctl", "/usr/bin/swanctl"}
	for _, p := range cand {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return filepath.Join(dir, "swanctl")
}
func (c *Config) PIDFile() string     { return filepath.Join(c.RunDir(), "daemon.pid") }
func (c *Config) ControlSock() string { return filepath.Join(c.RunDir(), "control.sock") }
func (c *Config) XrayLog() string     { return filepath.Join(c.LogDir(), "xray.log") }
func (c *Config) GatewayLog() string  { return filepath.Join(c.LogDir(), "gateway.log") }
func (c *Config) CharonLog() string   { return filepath.Join(c.LogDir(), "charon.log") }

func (c *Config) ServerAddr() string {
	if c.VPN.ServerName != "" {
		return c.VPN.ServerName
	}
	return "vless-gateway"
}

func (c *Config) Validate() error {
	if c.AutoUpdateMinutes < 0 || c.WatchdogIntervalSec < 5 {
		return fmt.Errorf("invalid intervals")
	}
	switch c.SelectOnUpdate {
	case "keep", "best":
	default:
		return fmt.Errorf("selectOnUpdate must be keep|best")
	}
	if c.VPN.Enabled {
		if len(c.VPN.Users) == 0 {
			return fmt.Errorf("vpn.users: add at least one VPN user (vgw config set-vpn-user)")
		}
		for _, u := range c.VPN.Users {
			if strings.TrimSpace(u.Name) == "" || len(u.Password) < 6 {
				return fmt.Errorf("vpn.users: user %q needs a name and password of 6+ chars", u.Name)
			}
		}
	}
	return nil
}

func Load() (*Config, error) {
	c := Default()
	c.Home = Home()
	data, err := os.ReadFile(c.File())
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", c.File(), err)
	}
	c.Home = Home()
	if c.Xray.BinPath == "" {
		c.Xray.BinPath = ""
	}
	return c, nil
}

func (c *Config) Save() error {
	if err := os.MkdirAll(c.Home, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.File() + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, c.File())
}

func (c *Config) EnsureDirs() error {
	for _, d := range []string{c.Home, c.BinDir(), c.RunDir(), c.LogDir(), c.DataDir(), c.SwDir(), c.PKIDir()} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return err
		}
	}
	return nil
}

func Platform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

// TProxyName returns the sockopt tproxy value for this mode.
func (x *XrayConfig) TProxyName() string {
	switch x.TProxyMode {
	case "on":
		return "tproxy"
	case "off":
		return "off"
	default:
		return "off"
	}
}
