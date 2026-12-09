package cache_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sextant/internal/sources/cache"
)

func TestCacheMemoryAndDiskPersistence(t *testing.T) {
	dir := t.TempDir()
	c1 := cache.New(time.Minute, dir)

	if _, ok := c1.Get("missing"); ok {
		t.Fatalf("expected cache miss")
	}

	c1.Set("k1", []byte("hello-world"))
	got, ok := c1.Get("k1")
	if !ok || string(got) != "hello-world" {
		t.Fatalf("expected hit from memory, got ok=%v val=%q", ok, string(got))
	}

	// Mutating returned slice must not corrupt cache entry.
	got[0] = 'X'
	got2, _ := c1.Get("k1")
	if string(got2) != "hello-world" {
		t.Fatalf("cache entry mutated via caller slice: %q", string(got2))
	}

	// Second cache instance pointing at same disk dir should hydrate from disk.
	c2 := cache.New(time.Minute, dir)
	got3, ok := c2.Get("k1")
	if !ok || string(got3) != "hello-world" {
		t.Fatalf("expected hit from disk cache, got ok=%v val=%q", ok, string(got3))
	}
}

func TestCacheExpiration(t *testing.T) {
	dir := t.TempDir()
	c := cache.New(10*time.Millisecond, dir)
	c.Set("short", []byte("temp"))
	time.Sleep(25 * time.Millisecond)

	if _, ok := c.Get("short"); ok {
		t.Fatalf("expected expired entry to miss")
	}
}

func TestCacheRestrictivePermissionsAndAtomicWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "subcache")
	c := cache.New(time.Minute, dir)
	c.Set("secret-key", []byte("cached-payload"))

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("expected cache dir mode 0700, got %04o", perm)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 cache file and no leftover temp files, got %d", len(entries))
	}
	if strings.HasPrefix(entries[0].Name(), ".tmp-") {
		t.Fatalf("unexpected leftover temp file %q", entries[0].Name())
	}
	fileInfo, err := os.Stat(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected cache file mode 0600, got %04o", perm)
	}
}
