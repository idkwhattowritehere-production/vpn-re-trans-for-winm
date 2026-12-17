// Package vpn manages the IKEv2 gateway for Windows 10 Mobile via
// strongSwan (charon + swanctl with kernel-libipsec TUN on rooted Android).
package vpn

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"vgw/internal/config"
	"vgw/internal/logx"
)

type Client struct {
	Name    string `json:"name"`
	Remote  string `json:"remote"`
	EstSecs int    `json:"estSeconds"`
}

type Manager struct {
	cfg *config.Config
	mu  sync.Mutex
	cmd *exec.Cmd
}

func New(cfg *config.Config) *Manager { return &Manager{cfg: cfg} }

func (m *Manager) Available() bool {
	_, err := os.Stat(m.cfg.CharonBin())
	if err == nil {
		return true
	}
	_, err = exec.LookPath("charon")
	return err == nil
}

// WriteConfigs renders strongswan.conf + swanctl connection files.
func (m *Manager) WriteConfigs(serverIP string) error {
	c := m.cfg
	if err := os.MkdirAll(c.SwDir(), 0700); err != nil {
		return err
	}
	sub := strings.TrimSuffix(c.VPN.Subnet, "/24")
	if !strings.Contains(sub, ".") {
		return fmt.Errorf("bad vpn subnet")
	}
	poolAddr := strings.TrimSuffix(c.VPN.Subnet, ".0/24")
	_ = sub
	ssConf := fmt.Sprintf(`charon {
  load_modular = yes
  load = kernel-libipsec kernel-netlink socket-default vici eap-identity eap-mschapv2 pem pkcs1 x509 pubkey revocation nonce random hmac sha1 sha2 md4 md5 aes des gmp updown
  plugins {
    kernel-libipsec {
      tun_device = tun_vgw
    }
    vici {
      socket = unix://%s/charon.vici
    }
  }
  filelog {
    charon {
      path = %s
      time_format = %%T
      default = 1
    }
  }
}
swanctl {
  socket = unix://%s/charon.vici
}
`, c.RunDir(), c.CharonLog(), c.RunDir())
	if err := os.WriteFile(filepath.Join(c.SwDir(), "strongswan.conf"), []byte(ssConf), 0600); err != nil {
		return err
	}

	dns := strings.TrimSuffix(c.VPN.Subnet, ".0/24") + ".1"
	users := c.VPN.Users
	var secrets strings.Builder
	for i, u := range users {
		secrets.WriteString(fmt.Sprintf(`secrets {
  eap-%s {
    id = %s
    secret = %s
  }
}
`, u.Name, u.Name, u.Password))
		_ = i
	}

	swanctl := fmt.Sprintf(`connections {
  win10m {
    version = 2
    proposals = aes256-sha256-modp2048,aes128-sha256-modp2048,aes128-sha1-modp2048
    rekey_time = 0s
    reauth_time = 0s
    fragmentation = yes
    mobike = no
    local {
      auth = pubkey
      certs = server.crt
      id = %s
    }
    remote {
      auth = eap-mschapv2
      eap_id = %%any
    }
    children {
      net {
        local_ts = 0.0.0.0/0
        esp_proposals = aes256-sha256-modp2048,aes128-sha256-modp2048
        rekey_time = 0s
        mode = transport
      }
    }
    pools = pool-vgw
    send_cert = always
  }
}

pools {
  pool-vgw {
    addrs = %s.0/24
    dns = %s
  }
}

%s`, m.cfg.ServerAddr(), poolAddr, dns, secrets.String())
	if err := os.WriteFile(filepath.Join(c.SwDir(), "swanctl.conf"), []byte(swanctl), 0600); err != nil {
		return err
	}
	return nil
}

// GeneratePKI creates a self-signed CA and a server certificate with proper
// SANs so Windows 10 Mobile can trust the gateway.
func (m *Manager) GeneratePKI(lanIP string) error {
	c := m.cfg
	if err := os.MkdirAll(c.PKIDir(), 0700); err != nil {
		return err
	}
	caKey, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "VGW Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	if err := writePEM(filepath.Join(c.PKIDir(), "ca.crt"), "CERTIFICATE", caDER); err != nil {
		return err
	}
	if err := writePEM(filepath.Join(c.PKIDir(), "ca.key"), "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(caKey)); err != nil {
		return err
	}

	srvKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	host := m.cfg.ServerAddr()
	sans := []string{host}
	if ip := net.ParseIP(lanIP); ip != nil {
		sans = append(sans, lanIP)
	}
	sans = append(sans, "127.0.0.1")
	ips := []net.IP{}
	if ip := net.ParseIP(lanIP); ip != nil {
		ips = append(ips, ip)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(5, 0, 0),
		DNSNames:     sans,
		IPAddresses:  ips,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	caCert, err := certFromPEM(filepath.Join(c.PKIDir(), "ca.crt"))
	if err != nil {
		return err
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	if err := writePEM(filepath.Join(c.PKIDir(), "server.crt"), "CERTIFICATE", srvDER); err != nil {
		return err
	}
	if err := writePEM(filepath.Join(c.PKIDir(), "server.key"), "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(srvKey)); err != nil {
		return err
	}

	// strongSwan expects certs+keys under swanctl/{x509,x509_key,...}
	for name, dir := range map[string]string{
		"ca.crt": "x509ca", "server.crt": "x509", "server.key": "private",
	} {
		d := filepath.Join(c.SwDir(), dir)
		if err := os.MkdirAll(d, 0700); err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(c.PKIDir(), name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(d, name), data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func writePEM(path, typ string, der []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return pem.Encode(f, &pem.Block{Type: typ, Bytes: der})
}

func certFromPEM(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(data)
	if blk == nil {
		return nil, fmt.Errorf("no PEM in %s", path)
	}
	return x509.ParseCertificate(blk.Bytes)
}

// Start launches charon and loads the swanctl config.
func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runningLocked() {
		return nil
	}
	if !m.Available() {
		return fmt.Errorf("charon binary not found (see docs/VPN-GATEWAY.md); install strongSwan or run scripts/build-strongswan-android.sh")
	}
	c := m.cfg
	cmd := exec.Command(c.CharonBin(), "--debug-dmn")
	cmd.Env = append(os.Environ(), "STRONGSWAN_CONF="+filepath.Join(c.SwDir(), "strongswan.conf"))
	logf, err := os.OpenFile(c.CharonLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		cmd.Stdout = logf
		cmd.Stderr = logf
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start charon: %w", err)
	}
	m.cmd = cmd
	logx.Infof("charon started (pid %d)", cmd.Process.Pid)
	if err := m.waitVici(10 * time.Second); err != nil {
		return err
	}
	if err := m.swanctl("--load-all", "--dir", c.SwDir()); err != nil {
		return fmt.Errorf("swanctl load: %w", err)
	}
	logx.Infof("IKEv2 gateway started")
	return nil
}

func (m *Manager) waitVici(d time.Duration) error {
	sock := filepath.Join(m.cfg.RunDir(), "charon.vici")
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sock); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("charon vici socket did not appear in %s", d)
}

func (m *Manager) swanctl(args ...string) error {
	c := m.cfg
	env := append(os.Environ(), "STRONGSWAN_CONF="+filepath.Join(c.SwDir(), "strongswan.conf"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.SwanctlBin(), args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("swanctl timed out after 15s: %s", strings.TrimSpace(string(out)))
		}
		return fmt.Errorf("%s: %s", err.Error(), strings.TrimSpace(string(out)))
	}
	return nil
}

func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd == nil {
		return
	}
	_ = m.cmd.Process.Kill()
	_, _ = m.cmd.Process.Wait()
	m.cmd = nil
	logx.Infof("IKEv2 gateway stopped")
}

func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runningLocked()
}

// runningLocked must be called with m.mu held (Start once deadlocked here by
// calling Running() re-entrantly).
func (m *Manager) runningLocked() bool {
	if m.cmd == nil || m.cmd.Process == nil {
		return false
	}
	return m.cmd.Process.Signal(syscall.Signal(0)) == nil
}

func (m *Manager) Clients() ([]Client, error) {
	c := m.cfg
	env := append(os.Environ(), "STRONGSWAN_CONF="+filepath.Join(c.SwDir(), "strongswan.conf"))
	cmd := exec.Command(c.SwanctlBin(), "--list-sas")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parseSAS(string(out)), nil
}

func (m *Manager) ServerPort() int { return m.cfg.VPN.ServerPort }

var reSAS = regexp.MustCompile(`(?m)^\s*(\S+)\s*:\s*IKEv2.*?established\s+(\d+)s ago`)

func parseSAS(out string) []Client {
	var cs []Client
	blocks := strings.Split(out, "\n\n")
	for _, b := range blocks {
		lines := strings.Split(strings.TrimSpace(b), "\n")
		if len(lines) == 0 || !strings.Contains(b, "IKEv2") {
			continue
		}
		cl := Client{}
		for _, ln := range lines {
			f := strings.Fields(ln)
			if len(f) >= 3 && cl.Name == "" && strings.HasSuffix(f[0], ":") {
				cl.Name = strings.TrimSuffix(f[0], ":")
			}
			if strings.Contains(ln, "established") {
				for i, w := range f {
					if w == "established" && i+2 < len(f) && f[i+1] == "s" {
						cl.EstSecs, _ = strconv.Atoi(f[i+2])
					}
				}
			}
			if strings.HasPrefix(ln, "remote:") {
				if i := strings.Index(ln, "="); i > 0 {
					cl.Remote = strings.TrimSpace(strings.Split(ln[i+1:], ",")[0])
				}
			}
		}
		if cl.Name != "" {
			cs = append(cs, cl)
		}
	}
	return cs
}
