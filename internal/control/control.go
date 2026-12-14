// Package control implements the JSON-over-unix-socket RPC between the
// daemon (supervisor) and CLI/TUI clients.
package control

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"time"

	"vgw/internal/config"
)

type Request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Handler serves a control method.
type Handler func(method string, params json.RawMessage) (any, error)

// Serve listens on the control socket until ctx is done.
func Serve(ctx context.Context, sockPath string, h Handler) error {
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return err
	}
	defer ln.Close()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
				return err
			}
		}
		go handleConn(conn, h)
	}
}

func handleConn(conn net.Conn, h Handler) {
	defer conn.Close()
	rd := bufio.NewReader(conn)
	var req Request
	dec := json.NewDecoder(rd)
	if err := dec.Decode(&req); err != nil {
		write(conn, Response{OK: false, Error: "bad request: " + err.Error()})
		return
	}
	data, err := h(req.Method, req.Params)
	resp := Response{}
	if err != nil {
		resp.Error = err.Error()
	} else {
		resp.OK = true
		if data != nil {
			b, err := json.Marshal(data)
			if err == nil {
				resp.Data = b
			}
		}
	}
	write(conn, resp)
}

func write(conn net.Conn, r Response) {
	enc := json.NewEncoder(conn)
	_ = enc.Encode(r)
}

// Client talks to a running daemon.
type Client struct {
	sock string
}

func NewClient(cfg *config.Config) *Client {
	return &Client{sock: cfg.ControlSock()}
}

func (c *Client) call(method string, params any, timeout time.Duration, out any) error {
	conn, err := net.DialTimeout("unix", c.sock, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	p, _ := json.Marshal(params)
	req := Request{Method: method, Params: p}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return err
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return err
	}
	if !resp.OK {
		return &Error{Msg: resp.Error}
	}
	if out != nil && len(resp.Data) > 0 {
		return json.Unmarshal(resp.Data, out)
	}
	return nil
}

type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

type PingParams struct{ ID string }

func (c *Client) Status(timeout time.Duration) (map[string]any, error) {
	var st map[string]any
	err := c.call("status", nil, timeout, &st)
	return st, err
}

func (c *Client) Select(id string) error {
	return c.call("select", PingParams{ID: id}, 30*time.Second, nil)
}

func (c *Client) Refresh() error {
	return c.call("refresh", nil, 60*time.Second, nil)
}

func (c *Client) Stop() error {
	return c.call("stop", nil, 10*time.Second, nil)
}

func (c *Client) Ping() error {
	return c.call("ping", nil, 120*time.Second, nil)
}

func (c *Client) VPN(on bool) error {
	method := "vpn-off"
	if on {
		method = "vpn-on"
	}
	return c.call(method, nil, 30*time.Second, nil)
}
