// Package tui is the interactive console interface (Bubble Tea).
package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vgw/internal/config"
	"vgw/internal/control"
	"vgw/internal/probe"
	"vgw/internal/region"
	"vgw/internal/sub"
)

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
	statusOK    = lipgloss.NewStyle().Foreground(lipgloss.Color("46"))
	statusBad   = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	activeStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("46"))
	cursorStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	regionStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
)

type statusData struct {
	Version    string                  `json:"version"`
	VLESSState string                  `json:"vlessState"`
	Region     string                  `json:"region"`
	Server     string                  `json:"server"`
	ServerID   string                  `json:"serverId"`
	Latency    int                     `json:"latency"`
	UptimeSec  int64                   `json:"uptimeSec"`
	RxSpeed    int64                   `json:"rxSpeed"`
	TxSpeed    int64                   `json:"txSpeed"`
	VPNClients int                     `json:"vpnClients"`
	VPNRunning bool                    `json:"vpnRunning"`
	GatewayOn  bool                    `json:"gatewayOn"`
	TProxy     bool                    `json:"tproxy"`
	SubTitle   string                  `json:"subTitle"`
	LastError  string                  `json:"lastError"`
	Nodes      []sub.Node              `json:"nodes"`
	Pings      map[string]probe.Result `json:"pings"`
}

type tickMsg struct{}

type model struct {
	cfg    *config.Config
	client *control.Client
	st     statusData
	daemon bool
	cursor int // index into flat list
	query  string
	search bool
	errMsg string
	busy   string
}

func Run() int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		return 1
	}
	m := model{cfg: cfg, client: control.NewClient(cfg)}
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err = p.Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "tui:", err)
		return 1
	}
	return 0
}

func (m model) Init() tea.Cmd {
	return tea.Batch(refreshCmd(m.client), tickCmd())
}

func tickCmd() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func refreshCmd(c *control.Client) tea.Cmd {
	return func() tea.Msg {
		raw, err := c.Status(5 * time.Second)
		if err != nil {
			return statusData{VLESSState: "DAEMON OFFLINE"}
		}
		b, _ := json.Marshal(raw)
		var st statusData
		_ = json.Unmarshal(b, &st)
		return st
	}
}

func (m model) flatList() []sub.Node {
	grouped := sub.GroupNodes(m.st.Nodes)
	regions := sub.SortedRegionNames(grouped)
	var out []sub.Node
	for _, r := range regions {
		list := grouped[r]
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		for _, n := range list {
			if m.query == "" || strings.Contains(strings.ToLower(n.Name), strings.ToLower(m.query)) ||
				strings.Contains(strings.ToLower(r), strings.ToLower(m.query)) {
				out = append(out, n)
			}
		}
	}
	return out
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		return m, tea.Batch(refreshCmd(m.client), tickCmd())
	case statusData:
		m.st = msg
		m.daemon = msg.Nodes != nil || msg.ServerID != "" || msg.VLESSState != "DAEMON OFFLINE"
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.flatList())-1 {
				m.cursor++
			}
		case "enter":
			list := m.flatList()
			if m.cursor < len(list) {
				id := list[m.cursor].ID
				m.busy = "переключение…"
				go func() {
					_ = m.client.Select(id)
				}()
			}
		case "r":
			m.busy = "обновление подписки…"
			go func() { _ = m.client.Refresh() }()
		case "p":
			m.busy = "ping…"
			go func() { _ = m.client.Ping() }()
		case "/":
			m.search = true
		case "esc":
			m.search = false
			m.query = ""
		case "backspace":
			if m.search && len(m.query) > 0 {
				r := []rune(m.query)
				m.query = string(r[:len(r)-1])
			}
		case "g":
			if !m.daemon {
				m.startGateway()
			}
		default:
			if m.search {
				m.query += msg.String()
			}
		}
	}
	return m, nil
}

func (m *model) startGateway() {
	self, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(self, "gateway", "start")
	_ = cmd.Run()
}

func (m model) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render(fmt.Sprintf("╭─ VLESS GATEWAY v%s ─╮", m.st.Version)))
	b.WriteString("\n")

	if !m.daemon {
		b.WriteString(statusBad.Render("  daemon: OFFLINE — нажмите g для запуска") + "\n\n")
		b.WriteString(dimStyle.Render("  vgw gateway start | vgw help") + "\n")
		return b.String()
	}

	stateStyle := statusOK
	if m.st.VLESSState != "CONNECTED" {
		stateStyle = statusBad
	}
	b.WriteString(fmt.Sprintf("  VLESS:    %s\n", stateStyle.Render(m.st.VLESSState)))
	b.WriteString(fmt.Sprintf("  Gateway:  %s  (клиентов: %d)\n", vpnStr(m.st.VPNRunning), m.st.VPNClients))
	b.WriteString(fmt.Sprintf("  Uptime:   %s   RX/TX: %s / %s\n",
		fmtUptime(m.st.UptimeSec), fmtSpeed(m.st.RxSpeed), fmtSpeed(m.st.TxSpeed)))

	b.WriteString("  ─────────────────────────────────────\n")
	if m.st.Server != "" {
		flag := ""
		if m.st.Region != "" {
			flag = region.Flag(m.st.Region) + " "
		}
		b.WriteString(fmt.Sprintf("  %s%s\n", activeStyle.Render("ACTIVE NODE"), dimStyle.Render("  "+m.st.SubTitle)))
		b.WriteString(fmt.Sprintf("  %s%s / %s\n", flag, m.st.Region, m.st.Server))
		lat := "—"
		if m.st.Latency > 0 {
			lat = fmt.Sprintf("%d ms", m.st.Latency)
		}
		b.WriteString(fmt.Sprintf("  Latency: %s\n", lat))
	} else {
		b.WriteString(dimStyle.Render("  сервер не выбран\n"))
	}
	if m.st.LastError != "" {
		b.WriteString(statusBad.Render("  ! "+m.st.LastError) + "\n")
	}
	if m.busy != "" {
		b.WriteString(dimStyle.Render("  "+m.busy) + "\n")
	}

	b.WriteString("  ─────────────────────────────────────\n")
	b.WriteString(regionStyle.Render("  SERVERS") + "\n")
	if m.search {
		b.WriteString(cursorStyle.Render("  /"+m.query+"▏") + "\n")
	}
	list := m.flatList()
	if len(list) == 0 {
		b.WriteString(dimStyle.Render("  нет серверов (обновите: r)\n"))
	}
	lastRegion := ""
	for i, n := range list {
		if n.Region != lastRegion {
			lastRegion = n.Region
			b.WriteString("  " + regionStyle.Render(region.Flag(lastRegion)+" "+lastRegion) + "\n")
		}
		line := "    "
		if n.ID == m.st.ServerID {
			line += activeStyle.Render("● ")
		} else if i == m.cursor {
			line += cursorStyle.Render("▸ ")
		} else {
			line += "  "
		}
		name := trimRunes(n.Name, 32)
		if i == m.cursor {
			name = cursorStyle.Render(name)
		}
		line += name
		if r, ok := m.st.Pings[n.ID]; ok {
			if r.OK {
				line += dimStyle.Render(fmt.Sprintf("  %d ms", r.MS))
			} else {
				line += statusBad.Render("  down")
			}
		}
		if n.Proto != "vless" {
			line += dimStyle.Render("  [" + n.Proto + "]")
		}
		b.WriteString(line + "\n")
	}

	b.WriteString("\n" + dimStyle.Render("  ↑↓ навигация   ENTER выбрать   r подписка   p ping   / поиск   q выход"))
	return b.String()
}

func vpnStr(on bool) string {
	if on {
		return statusOK.Render("RUNNING")
	}
	return statusBad.Render("STOPPED")
}

func fmtUptime(secs int64) string {
	return fmt.Sprintf("%02d:%02d:%02d", secs/3600, (secs%3600)/60, secs%60)
}

func fmtSpeed(b int64) string {
	switch {
	case b >= 1<<20:
		return strconv.FormatFloat(float64(b)/(1<<20), 'f', 1, 64) + " MB/s"
	case b >= 1<<10:
		return strconv.FormatFloat(float64(b)/(1<<10), 'f', 1, 64) + " KB/s"
	default:
		return fmt.Sprintf("%d B/s", b)
	}
}

func trimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
