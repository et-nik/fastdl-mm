package main

import (
	"io/fs"
	"strconv"
	"sync"
	"testing"
	"time"
)

type testFileInfo struct {
	size int64
}

func (i testFileInfo) Name() string       { return "test.mdl" }
func (i testFileInfo) Size() int64        { return i.size }
func (i testFileInfo) Mode() fs.FileMode  { return 0 }
func (i testFileInfo) ModTime() time.Time { return time.Time{} }
func (i testFileInfo) IsDir() bool        { return false }
func (i testFileInfo) Sys() interface{}   { return nil }

// TestMRUCacheConcurrent reproduces the "concurrent map writes" crash:
// Put/Get are called from parallel goroutines, exactly like net/http does it
// for every request. Run with -race to catch conflicting accesses.
func TestMRUCacheConcurrent(t *testing.T) {
	const (
		goroutines = 8
		iterations = 2000
	)

	cache := NewMRUCache(64)

	var wg sync.WaitGroup

	for i := 0; i < goroutines; i++ {
		wg.Add(1)

		go func(worker int) {
			defer wg.Done()

			for j := 0; j < iterations; j++ {
				key := "models/player/" + strconv.Itoa((worker*iterations+j)%128) + ".mdl"
				cache.Put(key, &CacheFile{
					Contents: []byte(key),
					FileInfo: testFileInfo{size: int64(len(key))},
				})
				cache.Get(key)
				cache.Exists(key)
			}
		}(i)
	}

	wg.Wait()

	if cache.size > cache.capacity {
		t.Fatalf("cache size %d exceeds capacity %d", cache.size, cache.capacity)
	}
}

func TestMRUCacheEvictsLeastRecentlyUsed(t *testing.T) {
	cache := NewMRUCache(10)

	cache.Put("a", &CacheFile{Contents: []byte("a"), FileInfo: testFileInfo{size: 4}})
	cache.Put("b", &CacheFile{Contents: []byte("b"), FileInfo: testFileInfo{size: 4}})

	// Touch "a", so "b" becomes the least recently used item.
	if _, ok := cache.Get("a"); !ok {
		t.Fatal("expected a to be cached")
	}

	cache.Put("c", &CacheFile{Contents: []byte("c"), FileInfo: testFileInfo{size: 4}})

	if _, ok := cache.Get("b"); ok {
		t.Fatal("expected b to be evicted")
	}

	if _, ok := cache.Get("a"); !ok {
		t.Fatal("expected a to stay in cache")
	}
}
