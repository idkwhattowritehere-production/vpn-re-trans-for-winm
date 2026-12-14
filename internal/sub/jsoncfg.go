package sub

import (
	"encoding/json"
	"fmt"
)

// JSON subscription formats per INCY docs:
//   - array of full xray configs
//   - single full xray config (inbounds/outbounds/routing/dns)
//   - premium config object { settings: {...}, ... } possibly carrying
//     fallbackHosts; server entries may be embedded as "outbounds".
type xrayServer struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	Users   []struct {
		ID       string `json:"id"`
		Password string `json:"password"`
		Method   string `json:"method"`
		Flow     string `json:"flow"`
		Email    string `json:"email"`
	} `json:"users"`
}

type xrayStream struct {
	Network     string `json:"network"`
	Security    string `json:"security"`
	TLSSettings *struct {
		ServerName    string   `json:"serverName"`
		AllowInsecure bool     `json:"allowInsecure"`
		ALPN          []string `json:"alpn"`
		Fingerprint   string   `json:"fingerprint"`
	} `json:"tlsSettings"`
	RealitySettings *struct {
		ServerName  string   `json:"serverName"`
		Fingerprint string   `json:"fingerprint"`
		PublicKey   string   `json:"publicKey"`
		ShortID     string   `json:"shortId"`
		ALPN        []string `json:"alpn"`
	} `json:"realitySettings"`
	WSSettings *struct {
		Path    string            `json:"path"`
		Headers map[string]string `json:"headers"`
	} `json:"wsSettings"`
	GRPCSettings *struct {
		ServiceName string `json:"serviceName"`
	} `json:"grpcSettings"`
}

type xrayOutbound struct {
	Tag      string `json:"tag"`
	Protocol string `json:"protocol"`
	Settings struct {
		Vnext   []xrayServer `json:"vnext"`
		Servers []xrayServer `json:"servers"`
	} `json:"settings"`
	StreamSettings *xrayStream `json:"streamSettings"`
}

type fullConfig struct {
	Inbounds  json.RawMessage `json:"inbounds"`
	Outbounds []xrayOutbound  `json:"outbounds"`
	Settings  *struct {
		FallbackHosts []string `json:"fallbackHosts"`
	} `json:"settings"`
}

func parseJSON(body []byte) ([]Node, SpecialLines, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		var single fullConfig
		if err2 := json.Unmarshal(body, &single); err2 != nil {
			return nil, SpecialLines{}, fmt.Errorf("not a known JSON subscription shape")
		}
		raw = []json.RawMessage{body}
	}
	var nodes []Node
	var sp SpecialLines
	for _, item := range raw {
		var cfg fullConfig
		if err := json.Unmarshal(item, &cfg); err != nil {
			sp.Warnings = append(sp.Warnings, "skip one JSON config: unparseable")
			continue
		}
		for _, ob := range cfg.Outbounds {
			n, ok := nodeFromOutbound(ob)
			if ok {
				nodes = append(nodes, n)
			}
		}
	}
	if len(nodes) == 0 {
		return nil, sp, fmt.Errorf("json subscription has no connectable outbounds")
	}
	return nodes, sp, nil
}

func nodeFromOutbound(ob xrayOutbound) (Node, bool) {
	var proto string
	var srv *xrayServer
	var user struct{ id, pass, method, flow string }
	switch ob.Protocol {
	case "vless", "vmess":
		proto = ob.Protocol
		if len(ob.Settings.Vnext) == 0 {
			return Node{}, false
		}
		srv = &ob.Settings.Vnext[0]
		if len(srv.Users) == 0 {
			return Node{}, false
		}
		user.id = srv.Users[0].ID
		user.flow = srv.Users[0].Flow
	case "trojan", "shadowsocks":
		proto = ob.Protocol
		if len(ob.Settings.Servers) == 0 {
			return Node{}, false
		}
		srv = &ob.Settings.Servers[0]
		user.pass = srv.Users[0].Password
		user.method = srv.Users[0].Method
	case "socks", "http":
		proto = ob.Protocol
		if len(ob.Settings.Servers) == 0 {
			return Node{}, false
		}
		srv = &ob.Settings.Servers[0]
		user.id = srv.Users[0].ID
		user.pass = srv.Users[0].Password
	default:
		return Node{}, false
	}
	n := Node{
		Proto: proto, Host: srv.Address, Port: srv.Port,
		UUID: user.id, Password: user.pass, Method: user.method, Flow: user.flow,
		Name: ob.Tag,
	}
	if st := ob.StreamSettings; st != nil {
		n.Network = firstNonEmpty(st.Network, "tcp")
		n.Security = firstNonEmpty(st.Security, "none")
		switch {
		case st.TLSSettings != nil:
			n.SNI = st.TLSSettings.ServerName
			n.Insecure = st.TLSSettings.AllowInsecure
			n.ALPN = st.TLSSettings.ALPN
			n.Fp = st.TLSSettings.Fingerprint
		case st.RealitySettings != nil:
			n.Security = "reality"
			n.SNI = st.RealitySettings.ServerName
			n.Fp = st.RealitySettings.Fingerprint
			n.Pbk = st.RealitySettings.PublicKey
			n.Sid = st.RealitySettings.ShortID
			n.ALPN = st.RealitySettings.ALPN
		}
		if st.WSSettings != nil {
			n.WsPath = st.WSSettings.Path
			if h := st.WSSettings.Headers["Host"]; h != "" {
				n.WsHost = h
			}
		}
		if st.GRPCSettings != nil {
			n.GrpcSvc = st.GRPCSettings.ServiceName
		}
	} else {
		n.Network = "tcp"
		n.Security = "none"
	}
	return n, true
}
