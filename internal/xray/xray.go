// Package xray manages the Xray-core process: config generation from a
// subscription node, lifecycle control and traffic statistics.
package xray

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"vgw/internal/config"
	"vgw/internal/logx"
	"vgw/internal/sub"
)

type Manager struct {
	cfg      *config.Config
	mu       sync.Mutex
	cmd      *exec.Cmd
	confPath string
	procMu   sync.Mutex

	totalUp   int64
	totalDown int64
	rateUp    int64
	rateDown  int64
	havePrev  bool
}

func New(cfg *config.Config) *Manager {
	return &Manager{cfg: cfg}
}

// BuildConfig renders the full xray config for the given node.
func (m *Manager) BuildConfig(n sub.Node) ([]byte, error) {
	out, err := outboundFor(n)
	if err != nil {
		return nil, err
	}
	c := m.cfg.Xray
	full := map[string]any{
		"log": map[string]any{
			"loglevel": "warning",
			"access":   m.cfg.XrayLog() + ".access",
			"error":    m.cfg.XrayLog(),
		},
		"inbounds": []any{
			// TCP transparent redirect (iptables REDIRECT)
			map[string]any{
				"tag":      "tcp-in",
				"listen":   "0.0.0.0",
				"port":     c.TCPPort,
				"protocol": "dokodemo-door",
				"settings": map[string]any{"network": "tcp", "followRedirect": true},
				"streamSettings": map[string]any{
					"sockopt": map[string]any{"tproxy": c.TProxyName()},
				},
			},
			// UDP transparent proxy (iptables TPROXY)
			map[string]any{
				"tag":      "udp-in",
				"listen":   "0.0.0.0",
				"port":     c.UDPPort,
				"protocol": "dokodemo-door",
				"settings": map[string]any{"network": "udp", "followRedirect": true},
				"streamSettings": map[string]any{
					"sockopt": map[string]any{"tproxy": c.TProxyName()},
				},
			},
			// DNS forwarder for VPN clients (iptables REDIRECT :53)
			map[string]any{
				"tag":      "dns-in",
				"listen":   "0.0.0.0",
				"port":     c.DNSPort,
				"protocol": "dokodemo-door",
				"settings": map[string]any{"network": "tcp,udp", "address": "1.1.1.1", "port": 53},
			},
			// local SOCKS for probes / diagnostics
			map[string]any{
				"tag":      "socks-in",
				"listen":   "127.0.0.1",
				"port":     c.SocksPort,
				"protocol": "socks",
				"settings": map[string]any{"udp": true, "auth": "noauth"},
			},
			// gRPC stats API
			map[string]any{
				"tag":      "api",
				"listen":   "127.0.0.1",
				"port":     c.APIPort,
				"protocol": "dokodemo-door",
				"settings": map[string]any{"address": "127.0.0.1"},
			},
		},
		"outbounds": []any{
			out,
			map[string]any{"tag": "direct", "protocol": "freedom", "settings": map[string]any{}},
		},
		"routing": map[string]any{
			"domainStrategy": "AsIs",
			"rules": []any{
				map[string]any{"type": "field", "inboundTag": []string{"api"}, "outboundTag": "api"},
				map[string]any{"type": "field", "inboundTag": []string{"dns-in"}, "outboundTag": "proxy"},
			},
		},
		"stats": map[string]any{},
		"policy": map[string]any{
			"levels": map[string]any{
				"0": map[string]any{"statsUserUplink": true, "statsUserDownlink": true},
			},
			"system": map[string]any{
				"statsInboundUplink":   true,
				"statsInboundDownlink": true,
			},
		},
		"api": map[string]any{
			"tag":      "api",
			"services": []any{"StatsService"},
		},
	}

	data, err := json.MarshalIndent(full, "", "  ")
	if err != nil {
		return nil, err
	}
	return data, nil
}

func outboundFor(n sub.Node) (map[string]any, error) {
	tag := "proxy"
	mux := map[string]any{"enabled": true, "concurrency": 8}
	switch n.Proto {
	case "vless":
		set := map[string]any{"vnext": []any{map[string]any{
			"address": n.Host, "port": n.Port,
			"users": []any{map[string]any{
				"id": n.UUID, "encryption": "none", "flow": n.Flow, "level": 0,
			}},
		}}}
		return map[string]any{
			"tag": tag, "protocol": "vless", "settings": set,
			"streamSettings": streamSettings(n), "mux": mux,
		}, nil
	case "vmess":
		set := map[string]any{"vnext": []any{map[string]any{
			"address": n.Host, "port": n.Port,
			"users": []any{map[string]any{"id": n.UUID, "security": "auto", "level": 0}},
		}}}
		return map[string]any{
			"tag": tag, "protocol": "vmess", "settings": set,
			"streamSettings": streamSettings(n), "mux": mux,
		}, nil
	case "trojan":
		set := map[string]any{"servers": []any{map[string]any{
			"address": n.Host, "port": n.Port, "password": n.Password, "level": 0,
		}}}
		return map[string]any{
			"tag": tag, "protocol": "trojan", "settings": set,
			"streamSettings": streamSettings(n),
		}, nil
	case "shadowsocks":
		set := map[string]any{"servers": []any{map[string]any{
			"address": n.Host, "port": n.Port, "method": n.Method, "password": n.Password, "level": 0,
		}}}
		return map[string]any{"tag": tag, "protocol": "shadowsocks", "settings": set}, nil
	case "socks":
		set := map[string]any{"servers": []any{map[string]any{
			"address": n.Host, "port": n.Port,
			"users": []any{map[string]any{"user": n.UUID, "pass": n.Password}},
		}}}
		return map[string]any{"tag": tag, "protocol": "socks", "settings": set}, nil
	default:
		return nil, fmt.Errorf("protocol %q not supported", n.Proto)
	}
}

func streamSettings(n sub.Node) map[string]any {
	net := n.Network
	if net == "" {
		net = "tcp"
	}
	st := map[string]any{"network": net}
	switch net {
	case "ws":
		ws := map[string]any{"path": n.WsPath}
		if n.WsHost != "" {
			ws["headers"] = map[string]any{"Host": n.WsHost}
		}
		st["wsSettings"] = ws
	case "grpc":
		st["grpcSettings"] = map[string]any{"serviceName": n.GrpcSvc, "multiMode": false}
	case "httpupgrade":
		st["httpupgradeSettings"] = map[string]any{"path": n.WsPath, "host": firstNonEmpty(n.WsHost, n.Host)}
	}
	switch n.Security {
	case "tls":
		tls := map[string]any{
			"serverName":    firstNonEmpty(n.SNI, n.Host),
			"allowInsecure": n.Insecure,
		}
		if len(n.ALPN) > 0 {
			tls["alpn"] = n.ALPN
		}
		if n.Fp != "" {
			tls["fingerprint"] = n.Fp
		}
		st["security"] = "tls"
		st["tlsSettings"] = tls
	case "reality":
		st["security"] = "reality"
		st["realitySettings"] = map[string]any{
			"serverName":  firstNonEmpty(n.SNI, n.Host),
			"fingerprint": firstNonEmpty(n.Fp, "chrome"),
			"publicKey":   n.Pbk,
			"shortId":     n.Sid,
		}
	}
	return st
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Start (re)starts xray with the given node. It writes the config, validates
// with `xray -test`, then launches. On start failure the previous config is
// restored and an error returned.
func (m *Manager) Start(ctx context.Context, n sub.Node) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	conf := filepath.Join(m.cfg.RunDir(), "xray-config.json")
	// Xray-core v26+ rejects unknown file extensions (exit 23) even with
	// -format json, so the candidate must keep a .json extension.
	newConf := filepath.Join(m.cfg.RunDir(), "xray-config.new.json")
	data, err := m.BuildConfig(n)
	if err != nil {
		return err
	}
	if err := os.WriteFile(newConf, data, 0600); err != nil {
		return err
	}
	if err := m.testConfig(newConf); err != nil {
		os.Remove(newConf)
		return fmt.Errorf("config invalid: %w", err)
	}
	prevData, _ := os.ReadFile(conf)
	if err := os.Rename(newConf, conf); err != nil {
		return err
	}

	m.stopLocked()
	cmd := exec.Command(m.cfg.XrayBin(), "run", "-c", conf)
	cmd.Dir = m.cfg.Home
	logf, err := os.OpenFile(m.cfg.XrayLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		cmd.Stdout = logf
		cmd.Stderr = logf
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := cmd.Start(); err != nil {
		if prevData != nil {
			_ = os.WriteFile(conf, prevData, 0600)
			rc := exec.Command(m.cfg.XrayBin(), "run", "-c", conf)
			_ = rc.Start()
			m.cmd = rc
		}
		return fmt.Errorf("start xray: %w", err)
	}
	m.cmd = cmd
	m.confPath = conf
	logx.Infof("xray started (pid %d) node=%s", cmd.Process.Pid, n.Name)
	return nil
}

func (m *Manager) testConfig(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, m.cfg.XrayBin(), "run", "-test", "-c", path)
	out, err := c.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("config validation timed out (xray did not answer in 15s)")
		}
		return fmt.Errorf("%s: %s", strings.TrimSpace(err.Error()), logx.Redact(string(out)))
	}
	return nil
}

func (m *Manager) stopLocked() {
	if m.cmd == nil || m.cmd.Process == nil {
		return
	}
	_ = m.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _, _ = m.cmd.Process.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = m.cmd.Process.Kill()
		<-done
	}
	m.cmd = nil
}

func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

// Running reports whether the child process is alive.
func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd == nil || m.cmd.Process == nil {
		return false
	}
	return m.cmd.Process.Signal(syscall.Signal(0)) == nil
}

// Stats queries traffic counters via the local gRPC API using the xray CLI.
func (m *Manager) Stats() (up, down int64, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, m.cfg.XrayBin(), "api", "statsquery",
		"--server", "127.0.0.1:"+strconv.Itoa(m.cfg.Xray.APIPort), "-pattern", "")
	out, err := c.Output()
	if err != nil {
		return 0, 0, err
	}
	var q struct {
		Stat []struct {
			Name  string `json:"name"`
			Value int64  `json:"value"`
		} `json:"stat"`
	}
	if err := json.Unmarshal(out, &q); err != nil {
		return 0, 0, err
	}
	for _, st := range q.Stat {
		switch {
		case strings.Contains(st.Name, "uplink"):
			up += st.Value
		case strings.Contains(st.Name, "downlink"):
			down += st.Value
		}
	}
	m.procMu.Lock()
	if m.havePrev {
		if du, dd := up-m.totalUp, down-m.totalDown; du >= 0 && dd >= 0 {
			m.rateUp, m.rateDown = du, dd
		}
	}
	m.totalUp, m.totalDown, m.havePrev = up, down, true
	m.procMu.Unlock()
	return up, down, nil
}

// Rates returns traffic counters delta since the previous Stats() call.
func (m *Manager) Rates() (up, down int64) {
	m.procMu.Lock()
	defer m.procMu.Unlock()
	return m.rateUp, m.rateDown
}

// Totals returns cumulative uplink/downlink bytes.
func (m *Manager) Totals() (up, down int64) {
	m.procMu.Lock()
	defer m.procMu.Unlock()
	return m.totalUp, m.totalDown
}
