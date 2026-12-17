// Package cli implements every non-interactive command.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"vgw/internal/autostart"
	"vgw/internal/config"
	"vgw/internal/control"
	"vgw/internal/doctor"
	"vgw/internal/engine"
	"vgw/internal/hwid"
	"vgw/internal/installer"
	"vgw/internal/logx"
	"vgw/internal/netfix"
	"vgw/internal/probe"
	"vgw/internal/region"
	"vgw/internal/sub"
	"vgw/internal/tui"
)

func Run(args []string) int {
	netfix.Setup()
	if len(args) == 0 {
		return runTUI()
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "daemon":
		return runDaemon()
	case "gateway":
		return cmdGateway(rest)
	case "servers":
		return cmdServers(rest)
	case "select":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "usage: vgw select <server-id|name>")
			return 2
		}
		return cmdSelect(rest[0])
	case "subscription":
		return cmdSubscription(rest)
	case "ping":
		return cmdPing(rest)
	case "logs":
		return cmdLogs(rest)
	case "vpn":
		return cmdVPN(rest)
	case "config":
		return cmdConfig(rest)
	case "install":
		return cmdInstall(rest)
	case "doctor":
		return cmdDoctor()
	case "autostart":
		return cmdAutostart(rest)
	case "version", "--version", "-v":
		fmt.Printf("%s v%s (%s)\n", config.AppTitle, config.AppVersion, config.Platform())
		return 0
	case "tui":
		return runTUI()
	case "help", "--help", "-h":
		printHelp(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		printHelp(os.Stderr)
		return 2
	}
}

func printHelp(w io.Writer) {
	fmt.Fprintf(w, `%s v%s — консольный VLESS-шлюз для rooted Android TV

Использование:
  vgw                        TUI (интерактивный выбор серверов)
  vgw gateway start|stop|restart|status
  vgw servers [--by-latency]
  vgw select <id|name>
  vgw subscription update|info
  vgw ping
  vgw logs [gateway|xray|charon] [-f]
  vgw vpn status|clients|on|off|certgen
  vgw config [show|sub <url>|set <key> <value>|set-vpn-user <name> <pass>|set-hwid <UUID> [model] [osVer]|clear-hwid]
  vgw install [--bin <xray|strongswan>]
  vgw doctor
  vgw autostart install|remove
  vgw daemon                (внутренний: запускается через gateway start)
`, config.AppTitle, config.AppVersion)
}

func mustConfig() *config.Config {
	c, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	return c
}

func newClient(c *config.Config) *control.Client { return control.NewClient(c) }

// ---------- daemon ----------

func runDaemon() int {
	c := mustConfig()
	logx.SetFile(c.GatewayLog())
	logx.EnsureHome()
	_ = os.MkdirAll(c.RunDir(), 0700)
	// PID file: gateway status/stop rely on it when the control socket is
	// unresponsive (e.g. a child process wedge).
	if err := os.WriteFile(c.PIDFile(), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0600); err != nil {
		logx.Errorf("pid file: %v", err)
	}
	defer os.Remove(c.PIDFile())
	logx.Infof("daemon pid %d, control socket %s", os.Getpid(), c.ControlSock())
	if err := installer.EnsureDeviceIdentity(c); err != nil {
		logx.Errorf("device identity: %v", err)
		return 1
	}
	sup, err := engine.New(c)
	if err != nil {
		logx.Errorf("engine: %v", err)
		return 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		cancel()
		sup.Shutdown()
		os.Exit(0)
	}()

	handler := func(method string, params json.RawMessage) (any, error) {
		switch method {
		case "status":
			return sup.Status(true), nil
		case "select":
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			return nil, sup.Select(ctx, p.ID)
		case "refresh":
			sup.Refresh()
			return nil, nil
		case "ping":
			return sup.PingAll(ctx), nil
		case "vpn-on":
			sup.StartVPN(ctx)
			return nil, nil
		case "vpn-off":
			sup.StopVPN()
			return nil, nil
		case "stop":
			go func() { time.Sleep(200 * time.Millisecond); cancel(); sup.Shutdown(); os.Exit(0) }()
			return nil, nil
		default:
			return nil, fmt.Errorf("unknown method %q", method)
		}
	}

	go func() {
		logx.Infof("control RPC ready")
		if err := control.Serve(ctx, c.ControlSock(), handler); err != nil {
			logx.Errorf("control socket: %v", err)
		}
	}()
	if err := sup.Run(ctx); err != nil {
		logx.Errorf("supervisor: %v", err)
		return 1
	}
	sup.Shutdown()
	return 0
}

// ---------- gateway ----------

func cmdGateway(rest []string) int {
	c := mustConfig()
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "usage: vgw gateway start|stop|restart|status")
		return 2
	}
	switch rest[0] {
	case "start":
		if daemonAlive(c) {
			fmt.Println("gateway already running")
			return 0
		}
		return startDetached(c)
	case "stop":
		if daemonAlive(c) {
			if err := newClient(c).Stop(); err == nil {
				waitStopped(c, 10*time.Second)
				fmt.Println("gateway stopped")
				return 0
			}
		}
		// RPC path failed: fall back to the PID file (daemon wedged in a
		// child process but still alive).
		if pid := readPID(c); pid > 0 {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Signal(syscall.SIGTERM)
				waitStopped(c, 10*time.Second)
				fmt.Println("gateway stopped (SIGTERM via pid file)")
				return 0
			}
		}
		fmt.Println("gateway not running")
		return 0
	case "restart":
		cmdGateway([]string{"stop"})
		time.Sleep(500 * time.Millisecond)
		return cmdGateway([]string{"start"})
	case "status":
		return printStatus(c, false)
	default:
		fmt.Fprintln(os.Stderr, "usage: vgw gateway start|stop|restart|status")
		return 2
	}
}

func daemonAlive(c *config.Config) bool {
	_, err := newClient(c).Status(3 * time.Second)
	return err == nil
}

// readPID returns the daemon pid from the pid file if that process is alive.
func readPID(c *config.Config) int {
	data, err := os.ReadFile(c.PIDFile())
	if err != nil {
		return 0
	}
	pid := 0
	fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid)
	if pid <= 0 {
		return 0
	}
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err != nil {
		return 0
	}
	return pid
}

func startDetached(c *config.Config) int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cmd := exec.Command(self, "daemon")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	logf, err := os.OpenFile(c.GatewayLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		cmd.Stdout = logf
		cmd.Stderr = logf
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "start:", err)
		return 1
	}
	fmt.Printf("gateway started (pid %d)\n", cmd.Process.Pid)
	return 0
}

func waitStopped(c *config.Config, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !daemonAlive(c) {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func printStatus(c *config.Config, full bool) int {
	st, err := newClient(c).Status(5 * time.Second)
	if err != nil {
		if pid := readPID(c); pid > 0 {
			fmt.Printf("gateway: RUNNING (pid %d), но control RPC не отвечает — см. logs/gateway.log; перезапуск: vgw gateway restart\n", pid)
			return 0
		}
		fmt.Println("gateway: STOPPED (запустите: vgw gateway start)")
		return 0
	}
	fmt.Printf("VLESS:     %v\n", st["vlessState"])
	fmt.Printf("Region:    %v\n", orDash(st["region"]))
	fmt.Printf("Server:    %v\n", orDash(st["server"]))
	fmt.Printf("Latency:   %v ms\n", orZero(st["latency"]))
	fmt.Printf("Uptime:    %v\n", fmtUptime(st["uptimeSec"]))
	fmt.Printf("RX/TX:     %s / %s\n", fmtSpeed(st["rxSpeed"]), fmtSpeed(st["txSpeed"]))
	fmt.Printf("VPN:       running=%v clients=%v\n", st["vpnRunning"], st["vpnClients"])
	fmt.Printf("Gateway:   enabled=%v\n", st["gatewayOn"])
	if msg, ok := st["lastError"].(string); ok && msg != "" {
		fmt.Printf("Error:     %s\n", msg)
	}
	return 0
}

func orDash(v any) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return "—"
}
func orZero(v any) string {
	switch t := v.(type) {
	case float64:
		return fmt.Sprintf("%d", int64(t))
	case int64:
		return fmt.Sprintf("%d", t)
	}
	return "0"
}

func fmtUptime(v any) string {
	secs := 0
	switch t := v.(type) {
	case float64:
		secs = int(t)
	case int64:
		secs = int(t)
	}
	return fmt.Sprintf("%02d:%02d:%02d", secs/3600, (secs%3600)/60, secs%60)
}

func fmtSpeed(v any) string {
	b := int64(0)
	switch t := v.(type) {
	case float64:
		b = int64(t)
	case int64:
		b = t
	}
	switch {
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB/s", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KB/s", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B/s", b)
	}
}

// ---------- servers / select ----------

func cmdServers(rest []string) int {
	c := mustConfig()
	byLatency := hasFlag(rest, "--by-latency")
	st, err := newClient(c).Status(5 * time.Second)
	if err != nil {
		return offlineServers(c, byLatency)
	}
	raw, _ := json.Marshal(st["nodes"])
	var nodes []sub.Node
	_ = json.Unmarshal(raw, &nodes)
	if len(nodes) == 0 {
		return offlineServers(c, byLatency)
	}
	pings := map[string]probe.Result{}
	if m, ok := st["pings"].(map[string]any); ok {
		for id, v := range m {
			b, _ := json.Marshal(v)
			var r probe.Result
			_ = json.Unmarshal(b, &r)
			pings[id] = r
		}
	}
	active, _ := st["serverId"].(string)
	printServers(nodes, pings, active, byLatency)
	return 0
}

func offlineServers(c *config.Config, byLatency bool) int {
	store := sub.NewStore(c)
	if err := store.LoadFromDisk(); err != nil {
		fmt.Fprintln(os.Stderr, "нет подписки: выполните vgw config sub <url> и запустите gateway")
		return 1
	}
	snap, err := store.Current()
	if err != nil {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pings := store2Pings(ctx, snap)
	printServers(snap.Nodes, pings, "", byLatency)
	return 0
}

func store2Pings(ctx context.Context, snap *sub.Snapshot) map[string]probe.Result {
	p := probe.New()
	return p.PingAll(ctx, snap.Nodes)
}

func printServers(nodes []sub.Node, pings map[string]probe.Result, active string, byLatency bool) {
	grouped := sub.GroupNodes(nodes)
	regions := sub.SortedRegionNames(grouped)
	for _, reg := range regions {
		list := grouped[reg]
		if byLatency {
			sort.Slice(list, func(i, j int) bool {
				pi, pj := pings[list[i].ID], pings[list[j].ID]
				if pi.OK != pj.OK {
					return pi.OK
				}
				return pi.MS < pj.MS
			})
		} else {
			sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		}
		fmt.Printf("\n%s\n", reg)
		for _, n := range list {
			mark := " "
			if n.ID == active {
				mark = "*"
			}
			lat := "  —  "
			if r, ok := pings[n.ID]; ok {
				if r.OK {
					lat = fmt.Sprintf("%3d ms", r.MS)
				} else {
					lat = "down"
				}
			}
			fmt.Printf(" %s %s  %-24s %s  [%s]\n", mark, region.Flag(reg), trim(n.Name, 30), lat, n.ID)
		}
	}
	fmt.Println("\n* — активный сервер. Переключение: vgw select <id|name>")
}

func trim(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func cmdSelect(id string) int {
	c := mustConfig()
	if err := newClient(c).Select(id); err != nil {
		fmt.Fprintln(os.Stderr, "select:", err)
		return 1
	}
	fmt.Printf("selected: %s\n", id)
	return 0
}

// ---------- subscription ----------

func cmdSubscription(rest []string) int {
	c := mustConfig()
	sub2 := "info"
	if len(rest) > 0 {
		sub2 = rest[0]
	}
	switch sub2 {
	case "update":
		if daemonAlive(c) {
			if err := newClient(c).Refresh(); err != nil {
				fmt.Fprintln(os.Stderr, "update:", err)
				return 1
			}
			fmt.Println("subscription update requested")
			return 0
		}
		store := sub.NewStore(c)
		store.SetDevice(c.Device)
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		snap, changed, err := store.Refresh(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "update failed:", err)
			if snap == nil {
				return 1
			}
			fmt.Println("продолжает действовать предыдущая версия подписки")
		}
		if snap != nil {
			fmt.Printf("servers: %d (changed=%v)\n", len(snap.Nodes), changed)
		}
		return 0
	case "info":
		store := sub.NewStore(c)
		if daemonAlive(c) {
			st, err := newClient(c).Status(5 * time.Second)
			if err == nil {
				fmt.Printf("title:    %v\n", orDash(st["subTitle"]))
				fmt.Printf("updated:  %v\n", st["subAt"])
				fmt.Printf("next:     %v\n", st["subNext"])
				if ui, ok := st["userinfo"].(map[string]any); ok {
					printUserinfo(ui)
				}
				if a, ok := st["announce"].(string); ok && a != "" {
					fmt.Printf("announce: %s\n", a)
				}
				return 0
			}
		}
		if err := store.LoadFromDisk(); err != nil {
			fmt.Fprintln(os.Stderr, "нет сохранённой подписки")
			return 1
		}
		snap, _ := store.Current()
		fmt.Printf("title:    %s\n", snap.Title)
		fmt.Printf("updated:  %s\n", snap.FetchedAt.Format(time.RFC3339))
		fmt.Printf("servers:  %d\n", len(snap.Nodes))
		printUserinfo(map[string]any{
			"upload": snap.Userinfo.Upload, "download": snap.Userinfo.Download,
			"total": snap.Userinfo.Total, "expire": snap.Userinfo.Expire,
		})
		return 0
	default:
		fmt.Fprintln(os.Stderr, "usage: vgw subscription update|info")
		return 2
	}
}

func printUserinfo(ui map[string]any) {
	up := num(ui["upload"]) + num(ui["download"])
	total := num(ui["total"])
	used := "—"
	if total > 0 {
		used = fmt.Sprintf("%.1f%%", float64(up)/float64(total)*100)
	}
	fmt.Printf("traffic:  %s / %s (%s)\n", humanBytes(up), humanBytes(total), used)
	if exp := num(ui["expire"]); exp > 0 {
		t := time.Unix(exp, 0)
		days := int(time.Until(t).Hours() / 24)
		fmt.Printf("expires:  %s (%d дн.)\n", t.Format("2006-01-02"), days)
	}
}

func num(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case json.Number:
		n, _ := t.Int64()
		return n
	}
	return 0
}

func humanBytes(b int64) string {
	if b <= 0 {
		return "—"
	}
	const kb, mb, gb = 1 << 10, 1 << 20, 1 << 30
	switch {
	case b >= gb:
		return fmt.Sprintf("%.2f GB", float64(b)/gb)
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/mb)
	case b >= kb:
		return fmt.Sprintf("%.1f KB", float64(b)/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// ---------- ping ----------

func cmdPing(rest []string) int {
	c := mustConfig()
	if daemonAlive(c) {
		if err := newClient(c).Ping(); err == nil {
			fmt.Println("ping completed on daemon; см. vgw servers")
			return 0
		}
	}
	store := sub.NewStore(c)
	if err := store.LoadFromDisk(); err != nil {
		fmt.Fprintln(os.Stderr, "нет подписки")
		return 1
	}
	snap, _ := store.Current()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res := store2Pings(ctx, snap)
	ok := 0
	for _, r := range res {
		if r.OK {
			ok++
		}
	}
	fmt.Printf("reachable: %d/%d\n", ok, len(snap.Nodes))
	return 0
}

// ---------- logs ----------

func cmdLogs(rest []string) int {
	c := mustConfig()
	which := "gateway"
	follow := hasFlag(rest, "-f")
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		which = rest[0]
	}
	var path string
	switch which {
	case "xray":
		path = c.XrayLog()
	case "charon":
		path = c.CharonLog()
	default:
		path = c.GatewayLog()
	}
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "log not found:", path)
		return 1
	}
	defer f.Close()
	if !follow {
		_, _ = io.Copy(os.Stdout, f)
		return 0
	}
	_, _ = io.Copy(os.Stdout, f)
	for {
		buf := make([]byte, 4096)
		n, err := f.Read(buf)
		if n > 0 {
			os.Stdout.Write(buf[:n])
		}
		if err != nil {
			time.Sleep(500 * time.Millisecond)
		}
	}
}

func hasFlag(args []string, f string) bool {
	for _, a := range args {
		if a == f {
			return true
		}
	}
	return false
}

// ---------- vpn ----------

func cmdVPN(rest []string) int {
	c := mustConfig()
	subCmd := "status"
	if len(rest) > 0 {
		subCmd = rest[0]
	}
	switch subCmd {
	case "status":
		return printStatus(c, true)
	case "clients":
		st, err := newClient(c).Status(5 * time.Second)
		if err != nil {
			fmt.Println("gateway не запущен")
			return 1
		}
		fmt.Printf("clients: %v\n", st["vpnClients"])
		return 0
	case "on", "off":
		if !daemonAlive(c) {
			fmt.Fprintln(os.Stderr, "gateway не запущен")
			return 1
		}
		if err := newClient(c).VPN(subCmd == "on"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println("vpn", subCmd)
		return 0
	case "certgen":
		return installer.CertGen(c)
	default:
		fmt.Fprintln(os.Stderr, "usage: vgw vpn status|clients|on|off|certgen")
		return 2
	}
}

// ---------- config ----------

func cmdConfig(rest []string) int {
	c := mustConfig()
	if len(rest) == 0 {
		return installer.ShowConfig(c)
	}
	switch rest[0] {
	case "show":
		return installer.ShowConfig(c)
	case "sub":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "usage: vgw config sub <url>")
			return 2
		}
		if err := c.Save(); err != nil {
			return 1
		}
		c.SubscriptionURL = rest[1]
		if err := c.Save(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println("subscription URL saved (секреты не отображаются)")
		return 0
	case "set":
		if len(rest) < 3 {
			fmt.Fprintln(os.Stderr, "usage: vgw config set <key> <value>")
			return 2
		}
		return installer.SetKey(c, rest[1], rest[2])
	case "set-hwid":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "usage: vgw config set-hwid <UUID> [model] [osVersion]")
			return 2
		}
		h := strings.ToUpper(strings.TrimSpace(rest[1]))
		if len(h) != 36 || strings.Count(h, "-") != 4 {
			fmt.Fprintln(os.Stderr, "HWID must be a UUID (8-4-4-4-12), got:", rest[1])
			return 2
		}
		c.Device.HwidOverride = h
		c.Device.SendHWID = true
		if len(rest) > 2 && rest[2] != "" {
			c.Device.Model = rest[2]
		}
		if len(rest) > 3 && rest[3] != "" {
			c.Device.OSVer = rest[3]
		}
		if err := c.Save(); err != nil {
			return 1
		}
		fmt.Println("HWID set (используется во всех запросах подписки)")
		if len(rest) > 2 && rest[2] != "" {
			fmt.Println("device model:", c.Device.Model, "| os:", c.Device.OSVer)
		}
		return 0
	case "clear-hwid":
		c.Device.HwidOverride = ""
		if err := c.Save(); err != nil {
			return 1
		}
		fmt.Println("HWID override cleared — используется автосгенерированный")
		return 0
	case "set-vpn-user":
		if len(rest) < 3 {
			fmt.Fprintln(os.Stderr, "usage: vgw config set-vpn-user <name> <password>")
			return 2
		}
		c.VPN.Users = append(c.VPN.Users, config.VPNUser{Name: rest[1], Password: rest[2]})
		if err := c.Save(); err != nil {
			return 1
		}
		fmt.Println("vpn user added:", rest[1])
		return 0
	default:
		fmt.Fprintln(os.Stderr, "usage: vgw config [show|sub|set|set-vpn-user]")
		return 2
	}
}

// ---------- install / doctor / autostart ----------

func cmdInstall(rest []string) int {
	c := mustConfig()
	return installer.Run(c, rest)
}

func cmdDoctor() int {
	c := mustConfig()
	return doctor.Run(c)
}

func cmdAutostart(rest []string) int {
	c := mustConfig()
	action := "install"
	if len(rest) > 0 {
		action = rest[0]
	}
	switch action {
	case "install":
		return autostart.Install(c)
	case "remove":
		return autostart.Remove(c)
	case "status":
		return autostart.Status(c)
	default:
		fmt.Fprintln(os.Stderr, "usage: vgw autostart install|remove|status")
		return 2
	}
}

// ensureDeviceIdentity fills Device.ID/HWID on first run.
func EnsureDeviceIdentity(c *config.Config) error {
	if c.Device.ID == "" {
		id, err := hwid.RandomDeviceID()
		if err != nil {
			return err
		}
		c.Device.ID = id
		c.Device.HWID = hwid.FromDeviceID(id)
		return c.Save()
	}
	if c.Device.HWID == "" {
		c.Device.HWID = hwid.FromDeviceID(c.Device.ID)
		return c.Save()
	}
	return nil
}

// runTUI launches the interactive interface.
func runTUI() int { return tui.Run() }
