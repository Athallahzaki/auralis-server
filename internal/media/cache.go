package media

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"auralisserver/internal/config"
	"auralisserver/internal/store"
)

type job struct {
	done chan struct{}
	path string
	err  error
}

type Manager struct {
	cfg    config.Config
	store  *store.Store
	sem    chan struct{} // limits concurrent transcodes
	jobs   map[string]*job
	jobsMu sync.Mutex
}

func New(cfg config.Config, st *store.Store) *Manager {
	return &Manager{
		cfg:   cfg,
		store: st,
		sem:   make(chan struct{}, cfg.MaxTranscodes),
		jobs:  map[string]*job{},
	}
}

func (m *Manager) audioPath(id string) string {
	return filepath.Join(m.cfg.CacheDir, "audio", id+".opus")
}

func (m *Manager) WarmPath(id string) string {
	return filepath.Join(m.cfg.CacheDir, "warm", id+".opus")
}

func (m *Manager) tmpDir() string {
	return filepath.Join(m.cfg.CacheDir, "tmp")
}

// CachedPath returns the cached file for a track, dropping stale DB rows.
func (m *Manager) CachedPath(id string) (string, bool) {
	var p string
	if err := m.store.DB.QueryRow(`SELECT path FROM tracks WHERE video_id=?`, id).Scan(&p); err != nil {
		return "", false
	}
	if _, err := os.Stat(p); err != nil {
		m.store.DB.Exec(`DELETE FROM tracks WHERE video_id=?`, id)
		return "", false
	}
	return p, true
}

func (m *Manager) touchTrack(id string) {
	m.store.DB.Exec(`UPDATE tracks SET play_count=play_count+1, last_access=? WHERE video_id=?`, time.Now().Unix(), id)
}

func (m *Manager) TouchAccess(id string) {
	m.store.DB.Exec(`UPDATE tracks SET last_access=? WHERE video_id=?`, time.Now().Unix(), id)
}

func (m *Manager) countPlay(id string) (int, error) {
	var n int
	err := m.store.DB.QueryRow(`INSERT INTO stream_counts(video_id, full_streams) VALUES(?,1)
		ON CONFLICT(video_id) DO UPDATE SET full_streams=full_streams+1 RETURNING full_streams`, id).Scan(&n)
	return n, err
}

// commitToCache moves a finished Opus file into the permanent cache and indexes it.
func (m *Manager) commitToCache(id, src string, n int) {
	dst := m.audioPath(id)
	if err := os.Rename(src, dst); err != nil {
		slog.Error("cache commit failed", "id", id, "err", err)
		return
	}
	st, err := os.Stat(dst)
	if err != nil {
		return
	}
	now := time.Now().Unix()
	if _, err := m.store.DB.Exec(`INSERT OR REPLACE INTO tracks(video_id,path,size,play_count,last_access,cached_at) VALUES(?,?,?,?,?,?)`,
		id, dst, st.Size(), n, now, now); err != nil {
		slog.Error("cache index failed", "id", id, "err", err)
		os.Remove(dst)
		return
	}
	slog.Info("track cached", "id", id, "bytes", st.Size(), "plays", n)
}

// RecordPlay increments stream count and promotes the track to permanent cache
// once it reaches the configured threshold.
func (m *Manager) RecordPlay(id string) error {
	n, err := m.countPlay(id)
	if err != nil {
		return err
	}
	if _, ok := m.CachedPath(id); ok {
		m.touchTrack(id)
	} else if n >= m.cfg.Threshold {
		go func() {
			p, err := m.EnsureFile(context.Background(), id)
			if err != nil {
				return
			}
			if _, cached := m.CachedPath(id); !cached && filepath.Dir(p) == filepath.Dir(m.WarmPath(id)) {
				m.commitToCache(id, p, n)
			}
		}()
	}
	return nil
}

// recordFullStream is used by the live pipe path once a stream finished completely.
func (m *Manager) recordFullStream(id, tmp string) {
	n, err := m.countPlay(id)
	if err != nil {
		slog.Error("stream count failed", "id", id, "err", err)
		os.Remove(tmp)
		return
	}
	if _, cached := m.CachedPath(id); cached || n < m.cfg.Threshold {
		os.Remove(tmp)
		return
	}
	m.commitToCache(id, tmp, n)
}

// cleanWarm drops prefetched files nobody has touched for an hour.
func (m *Manager) cleanWarm() {
	dir := filepath.Join(m.cfg.CacheDir, "warm")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func (m *Manager) EvictLoop(ctx context.Context) {
	t := time.NewTicker(m.cfg.EvictEvery)
	defer t.Stop()
	for {
		m.evictOnce()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Manager) evictOnce() {
	m.cleanWarm()
	rows, err := m.store.DB.Query(`SELECT video_id, path, size, play_count, last_access FROM tracks`)
	if err != nil {
		slog.Error("evict query failed", "err", err)
		return
	}
	type row struct {
		id, path string
		size     int64
		score    float64
	}
	var all []row
	var total int64
	now := time.Now().Unix()
	for rows.Next() {
		var r row
		var plays, last int64
		if rows.Scan(&r.id, &r.path, &r.size, &plays, &last) != nil {
			continue
		}
		age := float64(now-last) / 86400
		if age < 0 {
			age = 0
		}
		r.score = float64(plays) / (1 + age)
		total += r.size
		all = append(all, r)
	}
	rows.Close()

	if total <= m.cfg.MaxCacheBytes && len(all) <= m.cfg.MaxTracks {
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].score < all[j].score })
	targetBytes := int64(float64(m.cfg.MaxCacheBytes) * 0.9)
	targetCount := int(float64(m.cfg.MaxTracks) * 0.9)
	evicted := 0
	for _, r := range all {
		if total <= targetBytes && len(all)-evicted <= targetCount {
			break
		}
		os.Remove(r.path)
		m.store.DB.Exec(`DELETE FROM tracks WHERE video_id=?`, r.id)
		total -= r.size
		evicted++
	}
	slog.Info("cache eviction", "evicted", evicted, "remaining_bytes", total)
}
