package main

import (
	"container/list"
	"io/fs"
	"sync"
)

const (
	defaultCacheSize = 50 * 1024 * 1024
)

type CacheFile struct {
	Contents []byte
	FileInfo fs.FileInfo
}

type cacheItem struct {
	key   string
	value *CacheFile
}

// MRUCache is a size-bounded LRU cache.
//
// It is safe for concurrent use: net/http serves every request in its own
// goroutine, so Put/Get are called from many goroutines at once. A single
// mutex guards the map, the list and the total size - they form one
// consistent data structure and can not be protected separately.
type MRUCache struct {
	mu       sync.Mutex
	capacity int64
	size     int64
	items    map[string]*list.Element
	order    *list.List
}

func NewMRUCache(capacity int64) *MRUCache {
	if capacity <= 0 {
		capacity = defaultCacheSize
	}

	return &MRUCache{
		capacity: capacity,
		items:    make(map[string]*list.Element),
		order:    list.New(),
	}
}

// Put stores the file in the cache. Files bigger than the whole cache
// capacity are not cached at all.
func (cache *MRUCache) Put(key string, value *CacheFile) {
	if value == nil || value.FileInfo == nil {
		return
	}

	size := value.FileInfo.Size()
	if size > cache.capacity {
		return
	}

	cache.mu.Lock()
	defer cache.mu.Unlock()

	if element, exists := cache.items[key]; exists {
		item := element.Value.(*cacheItem)
		cache.size += size - item.value.FileInfo.Size()
		item.value = value
		cache.order.MoveToFront(element)
		cache.evictLocked()

		return
	}

	element := cache.order.PushFront(&cacheItem{key: key, value: value})
	cache.items[key] = element
	cache.size += size

	cache.evictLocked()
}

func (cache *MRUCache) Exists(key string) bool {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	_, exists := cache.items[key]

	return exists
}

func (cache *MRUCache) Get(key string) (*CacheFile, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	element, exists := cache.items[key]
	if !exists {
		return nil, false
	}

	cache.order.MoveToFront(element)

	return element.Value.(*cacheItem).value, true
}

// evictLocked removes least recently used items until the cache fits
// into its capacity. Must be called with cache.mu held.
func (cache *MRUCache) evictLocked() {
	for cache.size > cache.capacity {
		element := cache.order.Back()
		if element == nil {
			cache.size = 0

			return
		}

		cache.order.Remove(element)

		item := element.Value.(*cacheItem)
		delete(cache.items, item.key)
		cache.size -= item.value.FileInfo.Size()
	}
}
