// Package router applies iptables rules that steer VPN-client traffic into
// Xray and act as a kill-switch: no client packet ever leaves for the WAN
// except through the VLESS tunnel or the local DNS redirect.
package router

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"vgw/internal/config"
	"vgw/internal/logx"
)

type Router struct {
	cfg      *config.Config
	ipt      string
	clientIF string // detected client TUN interface
	tproxy   bool
}

func New(cfg *config.Config) *Router {
	return &Router{cfg: cfg}
}

// suCmd runs a shell command as root with a hard timeout: on some devices
// iptables/ip can block on the xtables lock, which used to freeze the
// whole daemon (all execs here are bounded).
func suCmd(timeout time.Duration, shell string) *exec.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	c := exec.CommandContext(ctx, "su", "-c", shell)
	_ = cancel // CommandContext kills on timeout; cancel kept alive by ctx
	return c
}

func (r *Router) iptArgs(args ...string) *exec.Cmd {
	full := append([]string{r.ipt}, args...)
	return suCmd(10*time.Second, strings.Join(full, " "))
}

// Detect finds iptables and the client TUN interface.
func (r *Router) Detect() error {
	for _, c := range []string{"iptables", "/system/bin/iptables"} {
		if _, err := exec.LookPath(c); err == nil {
			r.ipt = c
			break
		}
	}
	if r.ipt == "" {
		return fmt.Errorf("iptables not found on device")
	}
	if out, err := suCmd(10*time.Second, "sh -c 'iptables -t mangle -N VGW_TPROXY_TEST 2>/dev/null && iptables -t mangle -A VGW_TPROXY_TEST -p udp -j TPROXY --on-port 15002 2>/dev/null && iptables -t mangle -D VGW_TPROXY_TEST -p udp -j TPROXY --on-port 15002 2>/dev/null; iptables -t mangle -X VGW_TPROXY_TEST 2>/dev/null; echo OK'").CombinedOutput(); err == nil && strings.Contains(string(out), "OK") {
		r.tproxy = true
	}
	return nil
}

func (r *Router) TProxySupported() bool { return r.tproxy }

// SetClientIF records the interface VPN clients arrive on (e.g. tun0).
func (r *Router) SetClientIF(name string) { r.clientIF = name }

// DetectClientIF finds the interface that owns the VPN gateway address.
func (r *Router) DetectClientIF() (string, error) {
	subnetGW := gatewayIP(r.cfg.VPN.Subnet)
	out, err := suCmd(5*time.Second, "ip -o addr show").Output()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, subnetGW) {
			f := strings.Fields(line)
			if len(f) >= 2 {
				return f[1], nil
			}
		}
	}
	return "", fmt.Errorf("interface with %s not found (VPN not up yet?)", subnetGW)
}

func gatewayIP(subnet string) string {
	// 10.8.0.0/24 -> 10.8.0.1
	parts := strings.SplitN(subnet, "/", 2)
	o := strings.Split(parts[0], ".")
	if len(o) != 4 {
		return parts[0]
	}
	o[3] = "1"
	return strings.Join(o, ".")
}

type rule struct{ table, chain, spec string }

// Rules builds the full ruleset.
func (r *Router) rules(tproxyMode string) []rule {
	c := r.cfg.Xray
	var rs []rule
	nat := func(chain, spec string) rule { return rule{"nat", chain, spec} }
	flt := func(chain, spec string) rule { return rule{"filter", chain, spec} }
	mgl := func(chain, spec string) rule { return rule{"mangle", chain, spec} }

	if r.clientIF == "" {
		return nil
	}
	cif := r.clientIF

	// DNS from VPN clients -> local xray dns-in (no DNS leak possible).
	rs = append(rs,
		nat("PREROUTING", "-i "+cif+" -p udp --dport 53 -j REDIRECT --to-ports "+itoa(c.DNSPort)),
		nat("PREROUTING", "-i "+cif+" -p tcp --dport 53 -j REDIRECT --to-ports "+itoa(c.DNSPort)),
	)
	// TCP -> transparent redirect into xray
	rs = append(rs, nat("PREROUTING", "-i "+cif+" -p tcp -j REDIRECT --to-ports "+itoa(c.TCPPort)))

	if tproxyMode == "on" && r.tproxy {
		// mangle PREROUTING runs before nat: exclude DNS, then TPROXY the rest
		rs = append(rs,
			mgl("PREROUTING", "-i "+cif+" -p udp --dport 53 -j RETURN"),
			mgl("PREROUTING", "-i "+cif+" -p udp -m mark ! --mark 1 -j TPROXY --on-port "+itoa(c.UDPPort)+" --tproxy-mark 1"),
		)
	} else {
		// kill-switch for UDP when TPROXY unavailable: block all client UDP egress
		rs = append(rs, flt("FORWARD", "-i "+cif+" -p udp -j REJECT"))
	}

	// Kill-switch: nothing from the client subnet leaves directly.
	rs = append(rs, flt("FORWARD", "-i "+cif+" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT"))
	rs = append(rs, flt("FORWARD", "-i "+cif+" -d "+r.cfg.VPN.Subnet+" -j ACCEPT"))
	rs = append(rs, flt("FORWARD", "-i "+cif+" -j DROP"))
	// block client access to the box's own non-service ports (LAN isolation)
	rs = append(rs, flt("INPUT", "-i "+cif+" -p tcp --dport "+itoa(c.TCPPort)+" -j DROP"))
	return rs
}

// Apply installs the ruleset (idempotent; removes previous VGW rules first).
func (r *Router) Apply() error {
	mode := r.cfg.Xray.TProxyMode
	if mode == "auto" && r.tproxy {
		mode = "on"
	}
	if mode == "auto" {
		mode = "off"
	}
	if r.clientIF == "" {
		if_, err := r.DetectClientIF()
		if err != nil {
			return err
		}
		r.clientIF = if_
	}
	r.RemoveAll()
	for _, rl := range r.rules(mode) {
		args := []string{"-t", rl.table, "-A", rl.chain}
		args = append(args, strings.Fields(rl.spec)...)
		args = append(args, "-m", "comment", "--comment", "vgw")
		if out, err := r.iptArgs(args...).CombinedOutput(); err != nil {
			logx.Warnf("iptables %s %s %s: %v", rl.table, rl.chain, rl.spec, strings.TrimSpace(string(out)))
		}
	}
	logx.Infof("router rules applied on %s (tproxy=%s)", r.clientIF, mode)
	return nil
}

// RemoveAll deletes every rule tagged with the vgw comment.
func (r *Router) RemoveAll() {
	for _, table := range []string{"nat", "filter", "mangle"} {
		for _, chain := range []string{"PREROUTING", "POSTROUTING", "FORWARD", "INPUT", "OUTPUT"} {
			for i := 0; i < 64; i++ {
				cmd := r.iptArgs("-t", table, "-D", chain, "-m", "comment", "--comment", "vgw")
				if err := cmd.Run(); err != nil {
					break
				}
			}
		}
	}
	// ip route for TPROXY marks
	_ = suCmd(5*time.Second, "ip rule del fwmark 1 lookup 100 2>/dev/null; ip route del local 0.0.0.0/0 dev lo table 100 2>/dev/null").Run()
}

// ApplyTProxyRouting adds policy routing needed for TPROXY mode.
func (r *Router) ApplyTProxyRouting() {
	if !r.tproxy {
		return
	}
	_ = suCmd(5*time.Second, "ip rule add fwmark 1 lookup 100").Run()
	_ = suCmd(5*time.Second, "ip route add local 0.0.0.0/0 dev lo table 100").Run()
}

func (r *Router) WANInterface() string {
	out, err := suCmd(5*time.Second, "ip route show default").Output()
	if err != nil {
		return ""
	}
	for _, f := range strings.Fields(string(out)) {
		if f == "dev" {
			continue
		}
	}
	f := strings.Fields(string(out))
	for i, s := range f {
		if s == "dev" && i+1 < len(f) {
			return f[i+1]
		}
	}
	return ""
}

func itoa(i int) string { return fmt.Sprintf("%d", i) }

// EnsureRunning checks /proc for iptables support helpers.
func (r *Router) EnsureRunning() error {
	if _, err := os.Stat("/proc/net/ip_tables_names"); err != nil {
		logx.Warnf("cannot read /proc/net/ip_tables_names (may still work via su)")
	}
	return nil
}
