package main

import (
	"hash/fnv"
	"sync"
	"time"
)

const rateLimitShardCount = 32

type sidLimiter struct {
	shards [rateLimitShardCount]rateLimitShard
	rate   float64
	burst  float64
}

type rateLimitShard struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newSIDLimiter(rate float64, burst int) *sidLimiter {
	if rate <= 0 {
		rate = 60
	}
	if burst < 1 {
		burst = 120
	}
	l := &sidLimiter{
		rate:  rate,
		burst: float64(burst),
	}
	for i := range l.shards {
		l.shards[i].buckets = make(map[string]*bucket)
	}
	go l.pruneLoop()
	return l
}

func (l *sidLimiter) shard(sid string) *rateLimitShard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(sid))
	return &l.shards[h.Sum32()%rateLimitShardCount]
}

func (l *sidLimiter) Allow(sid string) bool {
	if l == nil {
		return true
	}
	now := time.Now()
	sh := l.shard(sid)

	sh.mu.Lock()
	defer sh.mu.Unlock()

	b, ok := sh.buckets[sid]
	if !ok {
		sh.buckets[sid] = &bucket{tokens: l.burst - 1, last: now}
		return true
	}

	elapsed := now.Sub(b.last).Seconds()
	b.tokens += elapsed * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (l *sidLimiter) pruneLoop() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		now := time.Now()
		for i := range l.shards {
			sh := &l.shards[i]
			sh.mu.Lock()
			for sid, b := range sh.buckets {
				if now.Sub(b.last) > 10*time.Minute {
					delete(sh.buckets, sid)
				}
			}
			sh.mu.Unlock()
		}
	}
}
