package sub

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"vgw/internal/region"
)

// Parse decodes a subscription body into a Snapshot. Supported formats per
// INCY docs: base64-wrapped URI lists, plain URI lists, JSON arrays of full
// xray configs, a single full xray config, mixed bodies with special lines,
// and raw WireGuard/AmneziaWG .conf (detected, reported as unsupported nodes).
func Parse(body []byte) (*Snapshot, error) {
	s := &Snapshot{}
	rest := body

	// 1) Maybe base64-wrapped whole body.
	if looksBase64(body) {
		if dec, err := b64Decode(string(body)); err == nil {
			rest = dec
		}
	}

	text := strings.TrimSpace(string(rest))

	switch {
	case strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{"):
		nodes, sp, err := parseJSON([]byte(text))
		if err != nil {
			return nil, fmt.Errorf("json subscription: %w", err)
		}
		s.Nodes = nodes
		s.Warnings = sp.Warnings
		s.Title = sp.Title
	default:
		sp, nodes, w := parseLines(text)
		s.Title = sp.Title
		s.Announce = sp.Announce
		s.UpdateInterval = sp.UpdateInterval
		s.Nodes = nodes
		s.Warnings = w
		if len(s.Nodes) == 0 {
			// Mixed format: meta lines around a base64 block of links.
			if dec, err := decodeBase64Lines(text); err == nil && strings.Contains(dec, "://") {
				sp2, nodes2, w2 := parseLines(dec)
				s.Nodes = nodes2
				s.Warnings = append(s.Warnings, w2...)
				if s.Title == "" {
					s.Title = sp2.Title
				}
				if s.Announce == "" {
					s.Announce = sp2.Announce
				}
				if s.UpdateInterval == 0 {
					s.UpdateInterval = sp2.UpdateInterval
				}
			}
		}
	}

	if len(s.Nodes) == 0 {
		return nil, fmt.Errorf("no servers found in subscription body")
	}
	kept := s.Nodes[:0]
	for _, n := range s.Nodes {
		if isPlaceholder(n) {
			s.Warnings = append(s.Warnings,
				fmt.Sprintf("провайдер вернул заглушку %s:%d (проверьте заголовки/HWID профиля)", n.Host, n.Port))
			continue
		}
		kept = append(kept, n)
	}
	s.Nodes = kept
	if len(s.Nodes) == 0 {
		return nil, fmt.Errorf("подписка содержит только заглушки 0.0.0.0:1 — провайдер отклонил профиль клиента (заголовки/HWID)")
	}
	for i := range s.Nodes {
		n := &s.Nodes[i]
		if n.ID == "" {
			key := n.Link
			if key == "" {
				key = n.Proto + "|" + n.Host + "|" + strconv.Itoa(n.Port) + "|" + n.Name
			}
			sum := sha256.Sum256([]byte(key))
			n.ID = hex.EncodeToString(sum[:8])
		}
		splitName(n)
	}
	return s, nil
}

// isPlaceholder reports provider stubs like 0.0.0.0:1 that appear when the
// INCY profile (headers/HWID) is rejected or quota is exhausted.
func isPlaceholder(n Node) bool {
	if n.Host == "" || n.Host == "0.0.0.0" || n.Host == "127.0.0.1" || n.Host == "::1" {
		return true
	}
	return n.Port <= 1
}

// decodeBase64Lines tries to decode every line as base64 and concatenates
// the results (for bodies mixing metadata lines with a base64 link block).
func decodeBase64Lines(text string) (string, error) {
	var out strings.Builder
	found := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.Contains(line, "://") {
			continue
		}
		dec, err := b64Decode(line)
		if err != nil {
			continue
		}
		out.Write(dec)
		out.WriteByte('\n')
		found = true
	}
	if !found {
		return "", fmt.Errorf("no base64 lines")
	}
	return out.String(), nil
}

func looksBase64(b []byte) bool {
	t := strings.TrimSpace(string(b))
	if t == "" || strings.Contains(t, "://") {
		return false
	}
	if strings.HasPrefix(t, "[") || strings.HasPrefix(t, "{") {
		return false
	}
	compact := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' {
			return -1
		}
		return r
	}, t)
	if len(compact) < 16 {
		return false
	}
	for _, r := range compact {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '/' || r == '-' || r == '_' || r == '=') {
			return false
		}
	}
	return true
}

func b64Decode(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' {
			return -1
		}
		return r
	}, s)
	if out, err := base64.StdEncoding.DecodeString(s); err == nil {
		return out, nil
	}
	s = strings.NewReplacer("-", "+", "_", "/").Replace(s)
	if pad := len(s) % 4; pad != 0 {
		s += strings.Repeat("=", 4-pad)
	}
	return base64.StdEncoding.DecodeString(s)
}

// parseLines handles plain and mixed bodies.
func parseLines(text string) (SpecialLines, []Node, []string) {
	var sp SpecialLines
	var nodes []Node
	var warns []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "#profile-title:"):
			sp.Title = decodeInlineMeta(strings.TrimSpace(strings.TrimPrefix(line, "#profile-title:")))
		case strings.HasPrefix(line, "#announce:"):
			sp.Announce = decodeInlineMeta(strings.TrimSpace(strings.TrimPrefix(line, "#announce:")))
		case strings.HasPrefix(line, "#profile-update-interval:"):
			if h, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "#profile-update-interval:"))); err == nil {
				sp.UpdateInterval = h
			}
		case strings.HasPrefix(line, "#"):
			// other comments ignored
		case strings.Contains(line, "://autorouting/") || strings.Contains(line, "://routing/"):
			sp.Routing = append(sp.Routing, line)
		default:
			n, err := ParseLink(line)
			if err != nil {
				if isRecognizableScheme(line) {
					warns = append(warns, fmt.Sprintf("skip %s: %v", schemeOf(line), err))
				}
				continue
			}
			nodes = append(nodes, n)
		}
	}
	return sp, nodes, warns
}

func decodeInlineMeta(v string) string {
	if strings.HasPrefix(v, "base64:") {
		if dec, err := b64Decode(strings.TrimPrefix(v, "base64:")); err == nil {
			return strings.TrimSpace(string(dec))
		}
	}
	return v
}

func isRecognizableScheme(line string) bool {
	for _, p := range []string{"vless://", "vmess://", "trojan://", "ss://", "socks://", "socks5://", "hysteria2://", "hy2://", "ssr://", "tuic://", "hysteria://", "wireguard://", "wg://", "amneziawg://", "awg://"} {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

func schemeOf(line string) string {
	if i := strings.Index(line, "://"); i > 0 {
		return line[:i]
	}
	return "?"
}

// ParseLink parses one share URI into a Node.
func ParseLink(link string) (Node, error) {
	link = strings.TrimSpace(link)
	switch {
	case strings.HasPrefix(link, "vless://"):
		return parseVLESS(link)
	case strings.HasPrefix(link, "vmess://"):
		return parseVMess(link)
	case strings.HasPrefix(link, "trojan://"):
		return parseTrojan(link)
	case strings.HasPrefix(link, "ss://"):
		return parseSS(link)
	case strings.HasPrefix(link, "socks://"), strings.HasPrefix(link, "socks5://"):
		return parseSocks(link)
	case strings.HasPrefix(link, "wireguard://"), strings.HasPrefix(link, "wg://"),
		strings.HasPrefix(link, "amneziawg://"), strings.HasPrefix(link, "awg://"):
		return Node{}, fmt.Errorf("wireguard/amneziawg links are not connectable by this gateway")
	case strings.HasPrefix(link, "hysteria2://"), strings.HasPrefix(link, "hy2://"),
		strings.HasPrefix(link, "hysteria://"), strings.HasPrefix(link, "tuic://"), strings.HasPrefix(link, "ssr://"):
		return Node{}, fmt.Errorf("scheme not supported by xray transport set")
	default:
		return Node{}, fmt.Errorf("unknown link format")
	}
}

func splitName(n *Node) {
	name := strings.TrimSpace(n.Name)
	// emoji flag prefix often holds the country
	rest := name
	if r := []rune(rest); len(r) >= 2 && r[0] >= 0x1F1E6 && r[0] <= 0x1F1FF && r[1] >= 0x1F1E6 && r[1] <= 0x1F1FF {
		rest = strings.TrimSpace(string(r[2:]))
	}
	n.Name = strings.TrimSpace(name)
	if n.Region == "" {
		n.Region = region.DetectRegion(n.Name)
	}
	// Common separators: "Germany / Frankfurt", "DE | Frankfurt", "[DE] Frankfurt"
	for _, sep := range []string{" / ", " | ", " – ", " - ", "] "} {
		if i := strings.Index(rest, sep); i > 0 && n.City == "" {
			left := strings.TrimSpace(strings.Trim(rest[:i], "[]"))
			right := strings.TrimSpace(rest[i+len(sep):])
			if n.Region == "" {
				n.Region = region.DetectRegion(left)
			}
			if right != "" {
				n.City = right
			}
			rest = ""
			break
		}
	}
	if n.City == "" && rest != "" && n.Region != "" && strings.EqualFold(region.DetectRegion(rest), n.Region) {
		n.City = ""
	} else if n.City == "" {
		n.City = strings.TrimSpace(rest)
	}
}

func parseVLESS(link string) (Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return Node{}, err
	}
	if u.Scheme != "vless" {
		return Node{}, fmt.Errorf("not vless")
	}
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if err != nil || host == "" {
		return Node{}, fmt.Errorf("bad host/port")
	}
	q := u.Query()
	n := Node{
		Proto:  "vless",
		UUID:   u.User.Username(),
		Host:   host,
		Port:   port,
		Name:   u.Fragment,
		SNI:    q.Get("sni"),
		Flow:   q.Get("flow"),
		Fp:     q.Get("fp"),
		Pbk:    q.Get("pbk"),
		Sid:    q.Get("sid"),
		WsPath: q.Get("path"),
		WsHost: q.Get("host"),
		Link:   link,
	}
	if n.SNI == "" {
		n.SNI = q.Get("host")
	}
	n.Security = q.Get("security")
	if n.Security == "" {
		if q.Get("pbk") != "" {
			n.Security = "reality"
		} else {
			n.Security = "none"
		}
	}
	if v := q.Get("alpn"); v != "" {
		n.ALPN = strings.Split(v, ",")
	}
	n.Insecure = q.Get("allowInsecure") == "1" || strings.EqualFold(q.Get("allowInsecure"), "true")
	n.Network = q.Get("type")
	if n.Network == "" {
		n.Network = "tcp"
	}
	if n.Network == "grpc" {
		n.GrpcSvc = q.Get("serviceName")
	}
	if n.UUID == "" {
		return Node{}, fmt.Errorf("vless link without uuid")
	}
	return n, nil
}

type vmessJSON struct {
	Add  string      `json:"add"`
	Port interface{} `json:"port"`
	ID   string      `json:"id"`
	Aid  interface{} `json:"aid"`
	Scy  string      `json:"scy"`
	Net  string      `json:"net"`
	Type string      `json:"type"`
	Host string      `json:"host"`
	Path string      `json:"path"`
	TLS  string      `json:"tls"`
	Sni  string      `json:"sni"`
	FP   string      `json:"fp"`
	Alpn string      `json:"alpn"`
	PS   string      `json:"ps"`
}

func parseVMess(link string) (Node, error) {
	payload := strings.TrimPrefix(link, "vmess://")
	dec, err := b64Decode(payload)
	if err != nil {
		return Node{}, fmt.Errorf("vmess base64: %w", err)
	}
	var v vmessJSON
	if err := json.Unmarshal(dec, &v); err != nil {
		return Node{}, fmt.Errorf("vmess json: %w", err)
	}
	port, err := strconv.Atoi(fmt.Sprintf("%v", v.Port))
	if err != nil {
		return Node{}, fmt.Errorf("vmess port")
	}
	n := Node{
		Proto:  "vmess",
		UUID:   v.ID,
		Host:   v.Add,
		Port:   port,
		Name:   v.PS,
		SNI:    firstNonEmpty(v.Sni, v.Host),
		WsHost: v.Host,
		WsPath: v.Path,
		Fp:     v.FP,
		Link:   link,
	}
	n.Network = firstNonEmpty(v.Net, "tcp")
	n.Security = firstNonEmpty(v.TLS, "none")
	if v.Alpn != "" {
		n.ALPN = strings.Split(v.Alpn, ",")
	}
	if n.UUID == "" {
		return Node{}, fmt.Errorf("vmess without id")
	}
	return n, nil
}

func parseTrojan(link string) (Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return Node{}, err
	}
	if u.Scheme != "trojan" {
		return Node{}, fmt.Errorf("not trojan")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return Node{}, fmt.Errorf("trojan port")
	}
	q := u.Query()
	n := Node{
		Proto:    "trojan",
		Password: u.User.Username(),
		Host:     u.Hostname(),
		Port:     port,
		Name:     u.Fragment,
		SNI:      firstNonEmpty(q.Get("sni"), q.Get("peer")),
		Security: "tls",
		Network:  firstNonEmpty(q.Get("type"), "tcp"),
		WsPath:   q.Get("path"),
		WsHost:   q.Get("host"),
		Fp:       q.Get("fp"),
		Link:     link,
	}
	if n.Network == "grpc" {
		n.GrpcSvc = q.Get("serviceName")
	}
	if v := q.Get("alpn"); v != "" {
		n.ALPN = strings.Split(v, ",")
	}
	n.Insecure = q.Get("allowInsecure") == "1"
	if n.Password == "" {
		return Node{}, fmt.Errorf("trojan without password")
	}
	return n, nil
}

func parseSS(link string) (Node, error) {
	// SIP002: ss://base64(method:pass)@host:port#name  or  ss://method:pass@... (legacy, whole body b64)
	rest := strings.TrimPrefix(link, "ss://")
	frag := ""
	if i := strings.LastIndex(rest, "#"); i >= 0 {
		frag = rest[i+1:]
		rest = rest[:i]
	}
	name, _ := url.PathUnescape(frag)
	var userinfo, hostport string
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		userinfo, hostport = rest[:at], rest[at+1:]
	} else {
		// legacy 2022-blake3 style: whole is base64 of method:pass@host:port
		dec, err := b64Decode(rest)
		if err != nil {
			return Node{}, fmt.Errorf("ss base64: %w", err)
		}
		s := string(dec)
		at := strings.LastIndex(s, "@")
		if at < 0 {
			return Node{}, fmt.Errorf("ss bad body")
		}
		userinfo, hostport = s[:at], s[at+1:]
	}
	var method, pass string
	if strings.Contains(userinfo, ":") && !looksBase64([]byte(userinfo)) {
		if u, err := url.Parse("ss://" + url.QueryEscape(userinfo) + "@x"); err == nil {
			method = u.User.Username()
			pass, _ = u.User.Password()
		}
		if method == "" {
			parts := strings.SplitN(userinfo, ":", 2)
			method, pass = parts[0], parts[1]
		}
	} else if dec, err := b64Decode(userinfo); err == nil {
		parts := strings.SplitN(string(dec), ":", 2)
		if len(parts) != 2 {
			return Node{}, fmt.Errorf("ss userinfo")
		}
		method, pass = parts[0], parts[1]
	} else {
		return Node{}, fmt.Errorf("ss userinfo")
	}
	host, portStr, err := splitHostPort(hostport)
	if err != nil {
		return Node{}, err
	}
	port, _ := strconv.Atoi(portStr)
	return Node{
		Proto: "ss", Method: method, Password: pass,
		Host: host, Port: port, Name: name, Link: link,
	}, nil
}

func parseSocks(link string) (Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return Node{}, err
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return Node{}, fmt.Errorf("socks port")
	}
	pass, _ := u.User.Password()
	return Node{
		Proto: "socks", UUID: u.User.Username(), Password: pass,
		Host: u.Hostname(), Port: port, Name: u.Fragment, Link: link,
	}, nil
}

func splitHostPort(s string) (string, string, error) {
	if i := strings.LastIndex(s, ":"); i >= 0 {
		h := strings.Trim(s[:i], "[]")
		return h, s[i+1:], nil
	}
	return "", "", fmt.Errorf("no port in %q", s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
