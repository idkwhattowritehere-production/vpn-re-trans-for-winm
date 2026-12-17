// Package engine is the supervisor: it owns the subscription store, xray,
// the IKEv2 gateway, routing and the watchdog loop.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"vgw/internal/config"
	"vgw/internal/logx"
	"vgw/internal/probe"
	"vgw/internal/router"
	"vgw/internal/sub"
	"vgw/internal/vpn"
	"vgw/internal/xray"
)

type ConnState string

const (
	StateDisconnected ConnState = "DISCONNECTED"
	StateConnecting   ConnState = "CONNECTING"
	StateConnected    ConnState = "CONNECTED"
	StateReconnecting ConnState = "RECONNECTING"
)

type State struct {
	ActiveID    string    `json:"activeId"`
	ActiveName  string    `json:"activeName"`
	ActiveSince time.Time `json:"activeSince"`
}

type Status struct {
	Version    string                  `json:"version"`
	VLESSState ConnState               `json:"vlessState"`
	Region     string                  `json:"region"`
	Server     string                  `json:"server"`
	ServerID   string                  `json:"serverId"`
	Latency    int                     `json:"latency"`
	UptimeSec  int64                   `json:"uptimeSec"`
	RxSpeed    int64                   `json:"rxSpeed"`
	TxSpeed    int64                   `json:"txSpeed"`
	TotalRx    int64                   `json:"totalRx"`
	TotalTx    int64                   `json:"totalTx"`
	VPNClients int                     `json:"vpnClients"`
	VPNRunning bool                    `json:"vpnRunning"`
	GatewayOn  bool                    `json:"gatewayOn"`
	TProxy     bool                    `json:"tproxy"`
	SubTitle   string                  `json:"subTitle"`
	SubAt      time.Time               `json:"subAt"`
	SubNext    time.Time               `json:"subNext"`
	Userinfo   sub.Userinfo            `json:"userinfo"`
	Announce   string                  `json:"announce"`
	LastError  string                  `json:"lastError,omitempty"`
	Nodes      []sub.Node              `json:"nodes,omitempty"`
	Pings      map[string]probe.Result `json:"pings,omitempty"`
}

type Supervisor struct {
	cfg    *config.Config
	store  *sub.Store
	xr     *xray.Manager
	vpn    *vpn.Manager
	router *router.Router
	pinger *probe.Pinger

	mu           sync.RWMutex
	state        State
	connState    ConnState
	lastErr      string
	stopping     bool
	rulesApplied bool
	subsTimer    *time.Timer
	refreshCh    chan struct{}
}

func New(cfg *config.Config) (*Supervisor, error) {
	if err := cfg.EnsureDirs(); err != nil {
		return nil, err
	}
	st := &Supervisor{
		cfg:       cfg,
		store:     sub.NewStore(cfg),
		xr:        xray.New(cfg),
		vpn:       vpn.New(cfg),
		router:    router.New(cfg),
		pinger:    probe.New(),
		refreshCh: make(chan struct{}, 1),
	}
	if err := st.store.LoadFromDisk(); err == nil {
		logx.Infof("subscription restored from disk")
	}
	_ = st.loadState()
	return st, nil
}

func (s *Supervisor) loadState() error {
	data, err := os.ReadFile(s.cfg.StateFile())
	if err != nil {
		return nil
	}
	return json.Unmarshal(data, &s.state)
}

func (s *Supervisor) saveState() {
	data, _ := json.MarshalIndent(s.state, "", "  ")
	tmp := s.cfg.StateFile() + ".tmp"
	_ = os.WriteFile(tmp, data, 0600)
	_ = os.Rename(tmp, s.cfg.StateFile())
}

// Run blocks until ctx is cancelled: boot sequence + watchdog loop.
func (s *Supervisor) Run(ctx context.Context) error {
	logx.Infof("%s v%s starting", config.AppTitle, config.AppVersion)
	if s.cfg.Device.HWID == "" {
		return fmt.Errorf("device identity not initialized (run: vgw install)")
	}

	s.setConn(StateConnecting)
	if _, err := s.store.Current(); err != nil {
		if s.cfg.SubscriptionURL == "" {
			s.setErr("subscription URL is not configured (vgw config sub <url>)")
		} else {
			if _, _, err := s.store.Refresh(ctx); err != nil {
				s.setErr("subscription fetch failed: " + err.Error())
			}
		}
	}
	s.applyNode(ctx)
	s.startVPN(ctx)
	s.router.ApplyTProxyRouting()

	watch := time.NewTicker(time.Duration(s.cfg.WatchdogIntervalSec) * time.Second)
	defer watch.Stop()
	stats := time.NewTicker(2 * time.Second)
	defer stats.Stop()
	fails := 0
	subTimer := time.NewTimer(s.store.EffectiveInterval())
	defer subTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			logx.Infof("supervisor stopping")
			return nil
		case <-s.refreshCh:
			s.doRefresh(ctx)
			if !subTimer.Stop() {
				select {
				case <-subTimer.C:
				default:
				}
			}
			subTimer.Reset(s.store.EffectiveInterval())
		case <-subTimer.C:
			s.doRefresh(ctx)
			subTimer.Reset(s.store.EffectiveInterval())
		case <-watch.C:
			s.ensureReady(ctx)
			if s.checkAlive(ctx) {
				fails = 0
				s.mu.Lock()
				s.lastErr = ""
				s.mu.Unlock()
			} else {
				fails++
				if fails >= 3 {
					s.recover(ctx)
					fails = 0
				}
			}
		case <-stats.C:
			if _, _, err := s.xr.Stats(); err != nil {
				logx.Debugf("stats: %v", err)
			}
		}
	}
}

func (s *Supervisor) setConn(c ConnState) {
	s.mu.Lock()
	s.connState = c
	s.mu.Unlock()
}

func (s *Supervisor) setErr(msg string) {
	s.mu.Lock()
	s.lastErr = msg
	s.mu.Unlock()
	logx.Warnf("%s", msg)
}

// applyNode starts xray for the active (or best) node.
func (s *Supervisor) applyNode(ctx context.Context) {
	snap, err := s.store.Current()
	if err != nil {
		return
	}
	byID := snap.ByID()
	node, ok := byID[s.state.ActiveID]
	if !ok {
		// fall back: first available node by latency, else first node
		res := s.pinger.PingAll(ctx, snap.Nodes)
		if best := probe.Best(snap.Nodes, res); best != "" {
			node = byID[best]
		} else {
			node = snap.Nodes[0]
		}
		s.state.ActiveID = node.ID
		s.state.ActiveName = node.Name
	}
	s.state.ActiveID = node.ID
	s.state.ActiveName = node.Name
	if s.xr.Running() {
		s.xr.Stop()
	}
	s.setConn(StateConnecting)
	if err := s.xr.Start(ctx, node); err != nil {
		s.setErr("xray start: " + err.Error())
		s.setConn(StateDisconnected)
		return
	}
	s.state.ActiveSince = time.Now()
	s.saveState()
	s.mu.Lock()
	s.lastErr = ""
	s.mu.Unlock()
}

// startVPN starts the IKEv2 gateway and applies routing rules.
func (s *Supervisor) startVPN(ctx context.Context) {
	if !s.cfg.VPN.Enabled {
		return
	}
	logx.Infof("vpn: preparing config")
	lanIP := detectLANIP()
	if err := s.vpn.WriteConfigs(lanIP); err != nil {
		s.setErr("vpn config: " + err.Error())
		return
	}
	logx.Infof("vpn: starting charon")
	if err := s.vpn.Start(); err != nil {
		s.setErr("vpn: " + err.Error())
		return
	}
	logx.Infof("vpn: detecting router capabilities")
	if err := s.router.Detect(); err != nil {
		s.setErr("router: " + err.Error())
		return
	}
	if _, err := s.router.DetectClientIF(); err != nil {
		logx.Warnf("%v (rules will apply when a client connects)", err)
		return
	}
	logx.Infof("vpn: applying routing rules")
	if err := s.router.Apply(); err != nil {
		s.setErr("router apply: " + err.Error())
	}
}

// ensureReady retries the boot sequence when the network was down at start
// or when router rules still await the first client connection.
func (s *Supervisor) ensureReady(ctx context.Context) {
	if _, err := s.store.Current(); err != nil && s.cfg.SubscriptionURL != "" {
		if _, _, err := s.store.Refresh(ctx); err == nil {
			s.applyNode(ctx)
			s.startVPN(ctx)
		}
		return
	}
	if s.cfg.VPN.Enabled && s.vpn.Running() && !s.rulesApplied {
		if _, err := s.router.DetectClientIF(); err == nil {
			if err := s.router.Apply(); err == nil {
				s.rulesApplied = true
			}
		}
	}
}

// checkAlive probes egress through the proxy.
func (s *Supervisor) checkAlive(ctx context.Context) bool {
	if !s.xr.Running() {
		s.mu.Lock()
		s.connState = StateDisconnected
		s.mu.Unlock()
		return false
	}
	ok := s.probeHTTP(ctx)
	s.mu.Lock()
	if ok {
		s.connState = StateConnected
	} else {
		s.connState = StateReconnecting
	}
	s.mu.Unlock()
	return ok
}

// probeHTTP checks reachability through the local socks inbound.
func (s *Supervisor) probeHTTP(ctx context.Context) bool {
	tr := &http.Transport{
		Proxy: func(r *http.Request) (*url.URL, error) {
			return &url.URL{Scheme: "socks5", Host: "127.0.0.1:" + itoa(s.cfg.Xray.SocksPort)}, nil
		},
	}
	client := &http.Client{Transport: tr, Timeout: 8 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://www.gstatic.com/generate_204", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 204
}

func itoa(i int) string { return fmt.Sprintf("%d", i) }

// recover tries to bring the tunnel back: restart xray; on repeated failure
// fall back to the best-latency node.
func (s *Supervisor) recover(ctx context.Context) {
	logx.Warnf("watchdog: recovery started")
	s.setConn(StateReconnecting)
	snap, err := s.store.Current()
	if err != nil {
		return
	}
	byID := snap.ByID()
	node, ok := byID[s.state.ActiveID]
	if !ok {
		s.applyNode(ctx)
		return
	}
	s.xr.Stop()
	if err := s.xr.Start(ctx, node); err != nil {
		s.setErr("recovery xray: " + err.Error())
	}
	time.Sleep(2 * time.Second)
	if !s.probeHTTP(ctx) && s.cfg.AutoFallback {
		res := s.pinger.PingAll(ctx, snap.Nodes)
		if best := probe.Best(snap.Nodes, res); best != "" && best != s.state.ActiveID {
			logx.Infof("watchdog: falling back to best-latency node")
			s.state.ActiveID = best
			s.applyNode(ctx)
		}
	}
}

// Select switches the active node (xray-only restart, VPN stays up).
func (s *Supervisor) Select(ctx context.Context, id string) error {
	snap, err := s.store.Current()
	if err != nil {
		return err
	}
	byID := snap.ByID()
	node, ok := byID[id]
	if !ok {
		for _, n := range snap.Nodes {
			if strings.EqualFold(n.Name, id) || strings.EqualFold(n.ID, id) {
				node, ok = n, true
				break
			}
		}
	}
	if !ok {
		return fmt.Errorf("server %q not found", id)
	}
	logx.Infof("switching to %s (%s)", node.Name, node.ID)
	if err := s.xr.Start(ctx, node); err != nil {
		return err
	}
	s.state.ActiveID = node.ID
	s.state.ActiveName = node.Name
	s.state.ActiveSince = time.Now()
	s.saveState()
	s.setConn(StateConnecting)
	return nil
}

// Refresh triggers a subscription update (called from CLI/TUI).
func (s *Supervisor) Refresh() {
	select {
	case s.refreshCh <- struct{}{}:
	default:
	}
}

func (s *Supervisor) doRefresh(ctx context.Context) {
	snap, changed, err := s.store.Refresh(ctx)
	if err != nil {
		s.setErr("subscription update: " + err.Error())
		return
	}
	s.mu.Lock()
	s.lastErr = ""
	s.mu.Unlock()
	if !changed {
		return
	}
	active, ok := snap.ByID()[s.state.ActiveID]
	switch {
	case !ok:
		logx.Infof("active server disappeared, reselecting")
		s.applyNode(ctx)
	case !sameOutboundConfig(active, s.lastAppliedNode()):
		logx.Infof("active server config changed, reapplying")
		s.applyNode(ctx)
	default:
		logx.Infof("active server unchanged, connection kept")
	}
	if s.cfg.SelectOnUpdate == "best" {
		res := s.pinger.PingAll(ctx, snap.Nodes)
		if best := probe.Best(snap.Nodes, res); best != "" {
			_ = s.Select(ctx, best)
		}
	}
}

// lastAppliedNode re-parses the currently active node from the store for
// comparison with the fresh snapshot.
func (s *Supervisor) lastAppliedNode() sub.Node {
	snap, err := s.store.Current()
	if err != nil {
		return sub.Node{}
	}
	if n, ok := snap.ByID()[s.state.ActiveID]; ok {
		return n
	}
	return sub.Node{}
}

func sameOutboundConfig(a, b sub.Node) bool {
	return a.Host == b.Host && a.Port == b.Port && a.UUID == b.UUID &&
		a.Password == b.Password && a.Security == b.Security &&
		a.Network == b.Network && a.SNI == b.SNI && a.WsPath == b.WsPath &&
		a.Flow == b.Flow && a.Pbk == b.Pbk && a.Sid == b.Sid
}

// PingAll pings every server and returns results.
func (s *Supervisor) PingAll(ctx context.Context) map[string]probe.Result {
	snap, err := s.store.Current()
	if err != nil {
		return nil
	}
	return s.pinger.PingAll(ctx, snap.Nodes)
}

// StopVPN disables the IKEv2 gateway and removes routing rules.
func (s *Supervisor) StopVPN() {
	s.router.RemoveAll()
	s.vpn.Stop()
}

// StartVPN enables the IKEv2 gateway.
func (s *Supervisor) StartVPN(ctx context.Context) {
	s.startVPN(ctx)
}

// Shutdown stops everything in order.
func (s *Supervisor) Shutdown() {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	s.stopping = true
	s.mu.Unlock()
	s.router.RemoveAll()
	s.vpn.Stop()
	s.xr.Stop()
	logx.Infof("shutdown complete")
}

// Status assembles the full status snapshot (optionally with node list).
func (s *Supervisor) Status(withNodes bool) Status {
	s.mu.RLock()
	st := Status{
		Version:    config.AppVersion,
		VLESSState: s.connState,
		Server:     s.state.ActiveName,
		ServerID:   s.state.ActiveID,
		LastError:  s.lastErr,
		GatewayOn:  s.cfg.VPN.Enabled,
		VPNRunning: s.vpn.Running(),
	}
	if !s.state.ActiveSince.IsZero() {
		st.UptimeSec = int64(time.Since(s.state.ActiveSince).Seconds())
	}
	s.mu.RUnlock()

	up, down := s.xr.Rates()
	tu, td := s.xr.Totals()
	st.TxSpeed, st.RxSpeed = up, down
	st.TotalTx, st.TotalRx = tu, td

	if r, ok := s.pinger.Get(s.state.ActiveID); ok && r.OK {
		st.Latency = r.MS
	}
	if snap, err := s.store.Current(); err == nil {
		st.SubTitle = snap.Title
		st.SubAt = snap.FetchedAt
		st.SubNext = snap.FetchedAt.Add(s.store.EffectiveInterval())
		st.Userinfo = snap.Userinfo
		st.Announce = snap.Announce
		if withNodes {
			st.Nodes = append([]sub.Node(nil), snap.Nodes...)
			st.Pings = s.pinger.Cached()
			for _, n := range st.Nodes {
				if n.ID == s.state.ActiveID {
					st.Region = regionName(n)
				}
			}
		}
	}
	if st.VPNRunning {
		if cs, err := s.vpn.Clients(); err == nil {
			st.VPNClients = len(cs)
		}
	}
	if s.router.TProxySupported() {
		st.TProxy = true
	}
	return st
}

func regionName(n sub.Node) string {
	if n.Region != "" {
		return n.Region
	}
	return "—"
}

func detectLANIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:53")
	if err != nil {
		return ""
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// SortedNodes returns nodes ordered by (region, name).
func SortedNodes(nodes []sub.Node) []sub.Node {
	out := append([]sub.Node(nil), nodes...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Region != out[j].Region {
			return out[i].Region < out[j].Region
		}
		return out[i].Name < out[j].Name
	})
	return out
}

var ErrNotRunning = errors.New("daemon is not running")
