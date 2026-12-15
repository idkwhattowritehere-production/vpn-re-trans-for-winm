// Package doctor implements Этап 1: device research checks.
package doctor

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"vgw/internal/config"
	"vgw/internal/netfix"
)

type check struct {
	name   string
	ok     bool
	detail string
}

func Run(c *config.Config) int {
	var checks []check
	add := func(name string, ok bool, detail string) {
		checks = append(checks, check{name, ok, detail})
	}

	add("root (su)", haveCmd("su"), "needed for iptables/charon")
	add("iptables", haveCmd("iptables") || fileExists("/system/bin/iptables"), "NAT/REDIRECT/TPROXY")
	add("ip", haveCmd("ip"), "routing")
	add("getprop", haveCmd("getprop"), "Android property query")

	abi := installerDetectABI()
	add("ABI", abi != "", abi)
	add("Android version", prop("ro.build.version.release") != "", prop("ro.build.version.release"))
	add("CPU", cpuInfo(), cpuInfoDetail())
	mem := memInfo()
	add("RAM", mem != "", mem)

	tunOK := fileExists("/dev/tun") || fileExists("/dev/net/tun")
	add("TUN device", tunOK, "/dev/net/tun")
	add("cgroup/proc net", fileExists("/proc/net"), "")

	hw, err := os.Stat(c.CharonBin())
	charonOK := err == nil && !hw.IsDir()
	add("charon (strongSwan)", charonOK, c.CharonBin())
	add("xray", fileExists(c.XrayBin()), c.XrayBin())

	add("config dir writable", dirWritable(c.Home), c.Home)
	add("subscription URL", c.SubscriptionURL != "", shortURL(c.SubscriptionURL))
	add("VPN users", len(c.VPN.Users) > 0, fmt.Sprintf("%d users", len(c.VPN.Users)))
	hwid := c.Device.EffectiveHWID()
	src := "auto"
	if c.Device.HwidOverride != "" {
		src = "manual"
	}
	add("device HWID", hwid != "", src+" "+shortID(hwid))
	add("DNS/certs", true, netfix.Describe())

	failed := 0
	fmt.Println("VLESS Gateway doctor")
	fmt.Println(strings.Repeat("─", 46))
	for _, ck := range checks {
		mark := "✔"
		if !ck.ok {
			mark = "✘"
			failed++
		}
		line := fmt.Sprintf(" %s %-24s %s", mark, ck.name, ck.detail)
		fmt.Println(line)
	}
	fmt.Println(strings.Repeat("─", 46))
	if !charonOK {
		fmt.Println("charon отсутствует — VPN-шлюз IKEv2 будет отключён.")
		fmt.Println("См. scripts/build-strongswan-android.sh или docs/VPN-GATEWAY.md")
	}
	fmt.Printf("platform: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	if failed > 0 {
		fmt.Printf("%d проверок не пройдено\n", failed)
		return 1
	}
	fmt.Println("все критичные проверки пройдены")
	return 0
}

func installerDetectABI() string {
	out, err := exec.Command("getprop", "ro.product.cpu.abi").Output()
	if err == nil && len(out) > 0 {
		return strings.TrimSpace(string(out))
	}
	return runtime.GOARCH
}

func haveCmd(name string) bool {
	_, err := exec.LookPath(name)
	if err == nil {
		return true
	}
	return fileExists("/system/bin/"+name) || fileExists("/system/xbin/"+name)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func prop(name string) string {
	out, err := exec.Command("getprop", name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func cpuInfo() bool {
	data, err := os.ReadFile("/proc/cpuinfo")
	return err == nil && len(data) > 0
}

func cpuInfoDetail() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	for _, ln := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(ln, "Hardware") || strings.Contains(ln, "model name") {
			return strings.TrimSpace(strings.SplitN(ln, ":", 2)[1])
		}
	}
	return "aarch64?"
}

func memInfo() string {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return ""
	}
	for _, ln := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(ln, "MemTotal") {
			return strings.TrimSpace(strings.SplitN(ln, ":", 2)[1])
		}
	}
	return ""
}

func dirWritable(p string) bool {
	if err := os.MkdirAll(p, 0700); err != nil {
		return false
	}
	probe := p + "/.w"
	if err := os.WriteFile(probe, []byte("x"), 0600); err != nil {
		return false
	}
	os.Remove(probe)
	return true
}

func shortURL(u string) string {
	if u == "" {
		return "(not set)"
	}
	if i := strings.Index(u, "?"); i > 0 {
		return u[:i] + "?…"
	}
	return u
}

func shortID(s string) string {
	if len(s) >= 8 {
		return s[:8] + "…"
	}
	return s
}
