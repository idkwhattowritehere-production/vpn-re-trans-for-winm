package sub

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"vgw/internal/config"
	"vgw/internal/logx"
	"vgw/internal/netfix"
)

// Fetcher downloads subscriptions with the INCY-compatible request profile
// documented at https://docs.incy.cc/subscription-format/ (request headers
// section). It never logs the URL or query secrets.
type Fetcher struct {
	Client  *http.Client
	Device  config.DeviceConfig
	LastRaw []byte
}

func NewFetcher(dev config.DeviceConfig) *Fetcher {
	return &Fetcher{
		Client: &http.Client{
			Timeout: 25 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        4,
				IdleConnTimeout:     30 * time.Second,
				TLSHandshakeTimeout: 10 * time.Second,
				TLSClientConfig:     &tls.Config{RootCAs: netfix.RootCAs()},
			},
		},
		Device: dev,
	}
}

func (f *Fetcher) incyHeaders(req *http.Request) {
	ver := f.Device.ClVer
	if ver == "" {
		ver = config.IncyVersion
	}
	client := f.Device.Client
	if client == "" {
		client = config.IncyClient
	}
	model := f.Device.Model
	if model == "" {
		model = "Android TV"
	}
	osv := f.Device.OSVer
	if osv == "" {
		osv = "9"
	}
	locale := f.Device.Locale
	if locale == "" {
		locale = "ru"
	}
	lang := locale
	if len(lang) == 2 {
		lang = lang + "-" + strings.ToUpper(lang)
	}
	req.Header.Set("User-Agent", client+"/"+ver+"/Android")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", lang)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("x-app-version", ver)
	req.Header.Set("x-device-locale", locale)
	req.Header.Set("x-client", client)
	req.Header.Set("x-device-os", "Android")
	req.Header.Set("x-ver-os", osv)
	req.Header.Set("x-device-model", model)
	if f.Device.SendHWID {
		if hwid := f.Device.EffectiveHWID(); hwid != "" {
			req.Header.Set("x-hwid", hwid)
			req.Header.Set("X-Device-ID", hwid)
		}
	}
}

// Fetch downloads and parses the subscription. Response headers carry
// metadata that overrides inline values.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (*Snapshot, error) {
	target := rawURL
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		snap, err := f.fetchOnce(ctx, target)
		if err == nil {
			return snap, nil
		}
		lastErr = err
		if strings.Contains(err.Error(), "subscription removed") {
			return nil, err // 404/410: no retry per INCY docs
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
		}
	}
	return nil, lastErr
}

func (f *Fetcher) fetchOnce(ctx context.Context, rawURL string) (*Snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	f.incyHeaders(req)
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return nil, fmt.Errorf("subscription removed (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("rate limited (HTTP 429)")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("subscription rejected (HTTP %d): check link/HWID binding", resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("server error (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}

	var body []byte
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") ||
		resp.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, fmt.Errorf("gzip: %w", err)
		}
		defer zr.Close()
		body, err = io.ReadAll(io.LimitReader(zr, 8<<20))
		if err != nil {
			return nil, err
		}
	} else {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, err
		}
		body = b
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("empty subscription body")
	}
	_ = f.LastRaw

	snap, err := Parse(body)
	if err != nil {
		return nil, err
	}
	snap.URL = rawURL
	snap.RawBody = body
	snap.FetchedAt = time.Now()

	// Header metadata has priority over inline values (per docs).
	if v := resp.Header.Get("profile-title"); v != "" {
		snap.Title = decodeInlineMeta(v)
	}
	if v := resp.Header.Get("announce"); v != "" {
		snap.Announce = decodeInlineMeta(v)
	}
	if v := resp.Header.Get("profile-update-interval"); v != "" {
		if h, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			snap.UpdateInterval = h
		}
	}
	if ui := resp.Header.Get("subscription-userinfo"); ui != "" {
		snap.Userinfo = parseUserinfo(ui)
	}
	if ui := resp.Header.Get("subscription-userinfo"); ui == "0" {
		snap.Userinfo = Userinfo{}
	}

	// new-domain / new-url handling: persist new location for future updates.
	newURL := followNewURL(resp.Header, rawURL)
	if newURL != "" && newURL != rawURL {
		logx.Infof("subscription location updated by provider")
		snap.URL = newURL
	}
	return snap, nil
}

func followNewURL(h http.Header, current string) string {
	if v := h.Get("new-url"); v != "" {
		return strings.TrimSpace(v)
	}
	if v := h.Get("new-domain"); v != "" {
		u, err := url.Parse(current)
		if err != nil {
			return ""
		}
		u.Host = strings.TrimSpace(v)
		return u.String()
	}
	return ""
}

func parseUserinfo(v string) Userinfo {
	ui := Userinfo{Raw: v}
	for _, part := range strings.Split(v, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		num, err := strconv.ParseInt(strings.TrimSpace(kv[1]), 10, 64)
		if err != nil {
			continue
		}
		switch strings.ToLower(kv[0]) {
		case "upload":
			ui.Upload = num
		case "download":
			ui.Download = num
		case "total":
			ui.Total = num
		case "expire":
			if num > 32000000000 { // ms per INCY docs
				num /= 1000
			}
			ui.Expire = num
		}
	}
	return ui
}
