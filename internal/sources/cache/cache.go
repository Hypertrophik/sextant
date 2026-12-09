package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type entry struct {
	expiresAt time.Time
	data      []byte
}

type diskPayload struct {
	ExpiresAt time.Time `json:"expiresAt"`
	Data      []byte    `json:"data"`
}

// Cache provides a thread-safe in-memory TTL cache backed optionally by a disk cache directory.
type Cache struct {
	mu  sync.RWMutex
	mem map[string]entry
	ttl time.Duration
	dir string
	now func() time.Time
}

// New creates a Cache with the given TTL and optional disk directory (empty string disables disk persistence).
func New(ttl time.Duration, diskDir string) *Cache {
	return &Cache{
		mem: make(map[string]entry),
		ttl: ttl,
		dir: diskDir,
		now: time.Now,
	}
}

// DefaultDiskDir returns the user cache subdirectory for sextant, or empty if unavailable.
func DefaultDiskDir(subdir string) string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "sextant", subdir)
}

// Get retrieves a cached payload if present and not expired.
func (c *Cache) Get(key string) ([]byte, bool) {
	if c == nil || c.ttl <= 0 {
		return nil, false
	}
	now := c.now()

	c.mu.RLock()
	e, ok := c.mem[key]
	c.mu.RUnlock()
	if ok && now.Before(e.expiresAt) {
		return append([]byte(nil), e.data...), true
	}

	if c.dir == "" {
		return nil, false
	}

	raw, err := os.ReadFile(c.diskPath(key))
	if err != nil {
		return nil, false
	}
	var payload diskPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false
	}
	if !now.Before(payload.ExpiresAt) {
		_ = os.Remove(c.diskPath(key))
		return nil, false
	}

	c.mu.Lock()
	c.mem[key] = entry{expiresAt: payload.ExpiresAt, data: payload.Data}
	c.mu.Unlock()
	return append([]byte(nil), payload.Data...), true
}

// Set stores a payload in memory and, when configured, persists it to disk.
func (c *Cache) Set(key string, value []byte) {
	if c == nil || c.ttl <= 0 {
		return
	}
	exp := c.now().Add(c.ttl)
	copied := append([]byte(nil), value...)

	c.mu.Lock()
	c.mem[key] = entry{expiresAt: exp, data: copied}
	c.mu.Unlock()

	if c.dir == "" {
		return
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return
	}
	raw, err := json.Marshal(diskPayload{ExpiresAt: exp, Data: copied})
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(c.dir, ".tmp-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, c.diskPath(key)); err != nil {
		_ = os.Remove(tmpPath)
	}
}

func (c *Cache) diskPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:])+".json")
}
