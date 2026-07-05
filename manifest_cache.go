package main

import (
	"container/list"
	"hash/fnv"
	"sync"
	"time"
)

const cacheShardCount = 32

type manifestCacheEntry struct {
	key         KeyInfo
	raw         []byte
	transformed []byte
	segmentSeq  map[string]int
	expiresAt   time.Time
}

type cacheShard struct {
	mu      sync.RWMutex
	entries map[string]manifestCacheEntry
	lru     *list.List
	lruKeys map[string]*list.Element
	max     int
}

type manifestCache struct {
	shards [cacheShardCount]*cacheShard
	ttl    time.Duration
}

func newManifestCache(maxEntries int, ttl time.Duration) *manifestCache {
	if maxEntries < cacheShardCount {
		maxEntries = cacheShardCount
	}
	perShard := maxEntries / cacheShardCount
	if perShard < 1 {
		perShard = 1
	}
	mc := &manifestCache{ttl: ttl}
	for i := range mc.shards {
		mc.shards[i] = &cacheShard{
			entries: make(map[string]manifestCacheEntry),
			lru:     list.New(),
			lruKeys: make(map[string]*list.Element),
			max:     perShard,
		}
	}
	return mc
}

func (mc *manifestCache) shard(key string) *cacheShard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return mc.shards[h.Sum32()%cacheShardCount]
}

func (mc *manifestCache) get(objectPath string) (manifestCacheEntry, bool) {
	now := time.Now()
	sh := mc.shard(objectPath)
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	e, ok := sh.entries[objectPath]
	if !ok || !e.expiresAt.After(now) {
		return manifestCacheEntry{}, false
	}
	return e, true
}

func (mc *manifestCache) put(objectPath string, entry manifestCacheEntry) {
	now := time.Now()
	if entry.expiresAt.IsZero() {
		entry.expiresAt = now.Add(mc.ttl)
	}
	sh := mc.shard(objectPath)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if el, ok := sh.lruKeys[objectPath]; ok {
		sh.lru.MoveToFront(el)
	} else {
		sh.lruKeys[objectPath] = sh.lru.PushFront(objectPath)
	}

	sh.entries[objectPath] = entry

	for len(sh.entries) > sh.max {
		back := sh.lru.Back()
		if back == nil {
			break
		}
		oldKey := back.Value.(string)
		sh.lru.Remove(back)
		delete(sh.lruKeys, oldKey)
		delete(sh.entries, oldKey)
	}
}

func (mc *manifestCache) findInDir(dir string) (manifestCacheEntry, string, bool) {
	now := time.Now()
	prefer := joinObject(dir, "media.m3u8")
	for i := range mc.shards {
		sh := mc.shards[i]
		sh.mu.RLock()
		if e, ok := sh.entries[prefer]; ok && e.expiresAt.After(now) {
			sh.mu.RUnlock()
			return e, prefer, true
		}
		for p, e := range sh.entries {
			if objectDir(p) == dir && e.expiresAt.After(now) {
				sh.mu.RUnlock()
				return e, p, true
			}
		}
		sh.mu.RUnlock()
	}
	return manifestCacheEntry{}, "", false
}
