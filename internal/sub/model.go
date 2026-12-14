// Package sub implements the Subscription Manager: fetching with an
// INCY-compatible HTTP profile, parsing every format documented at
// https://docs.incy.cc/subscription-format/, and storing the last good copy.
package sub

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Node is a single server extracted from the subscription.
type Node struct {
	ID     string `json:"id"` // stable hash of the raw link
	Proto  string `json:"proto"`
	Name   string `json:"name"`
	Region string `json:"region"` // country name (detected), "" if unknown
	City   string `json:"city"`   // remainder of the display name
	Host   string `json:"host"`
	Port   int    `json:"port"`

	UUID     string   `json:"uuid,omitempty"`     // vless/vmess
	Password string   `json:"password,omitempty"` // trojan/ss
	Method   string   `json:"method,omitempty"`   // ss cipher
	Security string   `json:"security,omitempty"` // tls | reality | none
	Network  string   `json:"network,omitempty"`  // tcp | ws | grpc | httpupgrade...
	SNI      string   `json:"sni,omitempty"`
	Flow     string   `json:"flow,omitempty"`
	Fp       string   `json:"fp,omitempty"`
	Pbk      string   `json:"pbk,omitempty"` // REALITY public key
	Sid      string   `json:"sid,omitempty"` // REALITY short id
	WsPath   string   `json:"wsPath,omitempty"`
	WsHost   string   `json:"wsHost,omitempty"`
	GrpcSvc  string   `json:"grpcSvc,omitempty"`
	ALPN     []string `json:"alpn,omitempty"`
	Insecure bool     `json:"insecure,omitempty"`

	Link string `json:"link"`
}

type Userinfo struct {
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Total    int64  `json:"total"`
	Expire   int64  `json:"expire"`
	Raw      string `json:"raw,omitempty"`
}

// Snapshot is one successfully parsed subscription fetch.
type Snapshot struct {
	FetchedAt      time.Time `json:"fetchedAt"`
	URL            string    `json:"url"`
	Title          string    `json:"title"`
	Announce       string    `json:"announce"`
	UpdateInterval int       `json:"updateInterval"` // hours, from server
	Userinfo       Userinfo  `json:"userinfo"`
	Nodes          []Node    `json:"nodes"`
	Warnings       []string  `json:"warnings,omitempty"`
	RawBody        []byte    `json:"-"`
}

// ByID returns a map id->node.
func (s *Snapshot) ByID() map[string]Node {
	m := make(map[string]Node, len(s.Nodes))
	for _, n := range s.Nodes {
		m[n.ID] = n
	}
	return m
}

// Grouped returns regions with nodes sorted by name.
func (s *Snapshot) Grouped() map[string][]Node {
	m := map[string][]Node{}
	for _, n := range s.Nodes {
		r := n.Region
		if r == "" {
			r = "Прочие"
		}
		m[r] = append(m[r], n)
	}
	return m
}

// Regions returns sorted region names.
func (s *Snapshot) Regions() []string {
	m := s.Grouped()
	rs := make([]string, 0, len(m))
	for r := range m {
		rs = append(rs, r)
	}
	sort.Slice(rs, func(i, j int) bool {
		if rs[i] == "Прочие" {
			return false
		}
		if rs[j] == "Прочие" {
			return true
		}
		return rs[i] < rs[j]
	})
	return rs
}

func (s *Snapshot) Validate() error {
	if s == nil || len(s.Nodes) == 0 {
		return fmt.Errorf("subscription contains no usable servers")
	}
	return nil
}

// ToJSON persists the snapshot: secrets required for reconnecting (UUID /
// password) are kept, but raw share links and the body are stripped so the
// stored file never contains full credential URLs.
func (s *Snapshot) ToJSON() ([]byte, error) {
	cp := *s
	cp.RawBody = nil
	cp.Nodes = append([]Node(nil), s.Nodes...)
	for i := range cp.Nodes {
		cp.Nodes[i].Link = ""
	}
	return json.Marshal(&cp)
}

// SpecialLines collects INCY inline metadata lines from a plain-text body.
type SpecialLines struct {
	Title          string
	Announce       string
	UpdateInterval int
	Routing        []string
	Warnings       []string
}

// GroupNodes groups nodes by region ("Прочие" last is handled by SortedRegionNames).
func GroupNodes(nodes []Node) map[string][]Node {
	m := map[string][]Node{}
	for _, n := range nodes {
		r := n.Region
		if r == "" {
			r = "Прочие"
		}
		m[r] = append(m[r], n)
	}
	return m
}

// SortedRegionNames sorts region names, "Прочие" goes last.
func SortedRegionNames(m map[string][]Node) []string {
	rs := make([]string, 0, len(m))
	for r := range m {
		rs = append(rs, r)
	}
	sort.Slice(rs, func(i, j int) bool {
		if rs[i] == "Прочие" {
			return false
		}
		if rs[j] == "Прочие" {
			return true
		}
		return strings.Compare(rs[i], rs[j]) < 0
	})
	return rs
}
