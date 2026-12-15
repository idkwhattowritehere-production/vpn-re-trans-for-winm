package sub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"vgw/internal/config"
	"vgw/internal/logx"
)

// Store keeps the current snapshot plus the last good copy. On a failed
// update the last good snapshot remains active (per requirements).
type Store struct {
	mu       sync.RWMutex
	cfg      *config.Config
	fetcher  *Fetcher
	current  *Snapshot
	lastGood *Snapshot
}

var ErrNoSubscription = errors.New("subscription not loaded yet")

func NewStore(cfg *config.Config) *Store {
	return &Store{cfg: cfg, fetcher: NewFetcher(cfg.Device)}
}

func (s *Store) SetDevice(dev config.DeviceConfig) {
	s.fetcher.Device = dev
}

// Current returns the active snapshot (last good on failed refresh).
func (s *Store) Current() (*Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current != nil {
		return s.current, nil
	}
	return nil, ErrNoSubscription
}

// LoadFromDisk restores a previously stored snapshot.
func (s *Store) LoadFromDisk() error {
	data, err := os.ReadFile(s.cfg.SubFile())
	if err != nil {
		if os.IsNotExist(err) {
			return ErrNoSubscription
		}
		return err
	}
	snap := &Snapshot{}
	if err := json.Unmarshal(data, snap); err != nil {
		return fmt.Errorf("parse stored subscription: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = snap
	s.lastGood = snap
	return nil
}

// Refresh fetches a new snapshot. Returns (snapshot, changed, error).
// If the fetch or parse fails, the stored copy stays active.
func (s *Store) Refresh(ctx context.Context) (*Snapshot, bool, error) {
	url := s.activeURL()
	if url == "" {
		return nil, false, ErrNoSubscription
	}
	snap, err := s.fetcher.Fetch(ctx, url)
	if err != nil {
		logx.Warnf("subscription update failed, keeping last good copy: %v", err)
		s.mu.RLock()
		defer s.mu.RUnlock()
		if s.current != nil {
			return s.current, false, err
		}
		return nil, false, err
	}
	s.mu.Lock()
	changed := s.snapshotChanged(snap)
	prevURL := ""
	if s.current != nil {
		prevURL = s.current.URL
	}
	s.current = snap
	s.lastGood = snap
	s.mu.Unlock()

	if snap.URL != prevURL && prevURL != "" {
		s.cfg.SubscriptionURL = snap.URL
		_ = s.cfg.Save()
	}
	if err := s.persist(snap); err != nil {
		logx.Warnf("persist subscription: %v", err)
	}
	logx.Infof("subscription updated: %d servers (changed=%v)", len(snap.Nodes), changed)
	return snap, changed, nil
}

// UpdateURL switches the subscription link (e.g. `vgw config sub <url>`).
func (s *Store) UpdateURL(u string) error {
	s.cfg.SubscriptionURL = u
	return s.cfg.Save()
}

func (s *Store) activeURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current != nil && s.current.URL != "" {
		return s.current.URL
	}
	return s.cfg.SubscriptionURL
}

func (s *Store) snapshotChanged(nu *Snapshot) bool {
	if s.current == nil {
		return true
	}
	old := s.current
	if len(old.Nodes) != len(nu.Nodes) {
		return true
	}
	om, nm := old.ByID(), nu.ByID()
	for id, on := range om {
		nn, ok := nm[id]
		if !ok || !sameNode(on, nn) {
			return true
		}
	}
	return false
}

func sameNode(a, b Node) bool {
	return a.Host == b.Host && a.Port == b.Port && a.UUID == b.UUID && a.Password == b.Password &&
		a.Security == b.Security && a.Network == b.Network && a.SNI == b.SNI &&
		a.WsPath == b.WsPath && a.GrpcSvc == b.GrpcSvc && a.Flow == b.Flow && a.Pbk == b.Pbk
}

func (s *Store) persist(snap *Snapshot) error {
	if err := os.MkdirAll(s.cfg.DataDir(), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(s.cfg.SubRawFile(), snap.RawBody, 0600); err != nil {
		return err
	}
	data, err := snap.ToJSON()
	if err != nil {
		return err
	}
	tmp := s.cfg.SubFile() + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.cfg.SubFile())
}

// EffectiveInterval returns the auto-update interval in minutes (server hint wins if shorter... server hint wins if present).
func (s *Store) EffectiveInterval() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	mins := s.cfg.AutoUpdateMinutes
	if s.current != nil && s.current.UpdateInterval > 0 {
		mins = s.current.UpdateInterval * 60
	}
	if mins <= 0 {
		mins = 360
	}
	return time.Duration(mins) * time.Minute
}
