package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestValidatorSessionCache(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	v := newValidator(rdb, "test-secret", "edge:play:", time.Hour)

	payload, _ := json.Marshal(Session{
		Kind:      "vod",
		ID:        "1",
		Prefix:    "videos/1/",
		CreatedAt: time.Now().Unix(),
	})
	mr.Set("edge:play:abc", string(payload))

	ctx := context.Background()
	s1, err := v.Load(ctx, "abc")
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	if s1.Kind != "vod" {
		t.Fatalf("unexpected kind %q", s1.Kind)
	}

	mr.Set("edge:play:abc", `{"kind":"vod","id":"2","prefix":"x/","created_at":1}`)
	s2, err := v.Load(ctx, "abc")
	if err != nil {
		t.Fatalf("cached load: %v", err)
	}
	if s2.ID != "1" {
		t.Fatalf("expected cached session id 1, got %q", s2.ID)
	}
}

func TestValidatorEpochRevocation(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	v := newValidator(rdb, "test-secret", "edge:play:", time.Hour)

	payload, _ := json.Marshal(Session{
		Kind:      "vod",
		ID:        "1",
		Prefix:    "videos/1/",
		CreatedAt: time.Now().Unix(),
		UserID:    "42",
		UserEpoch: 1,
	})
	mr.Set("edge:play:sid1", string(payload))
	mr.Set("user_epoch:42", "2")

	ctx := context.Background()
	sig := v.Sign("sid1")
	_, err = v.Authorize(ctx, "sid1", sig, "videos/1/master.m3u8")
	if err == nil {
		t.Fatal("expected revoked session to fail")
	}
}

func TestParsePlaylistDataSegmentSeq(t *testing.T) {
	raw := []byte("#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n#EXT-X-KEY:METHOD=AES-128\nseg0.ts\nseg1.ts\n")
	transformed, key, seq := parsePlaylistData(raw)
	if key.Method != "AES-128" {
		t.Fatalf("expected key method AES-128, got %q", key.Method)
	}
	if len(transformed) == 0 {
		t.Fatal("expected transformed playlist")
	}
	if seq["seg1.ts"] != 11 {
		t.Fatalf("expected seg1.ts sequence 11, got %d", seq["seg1.ts"])
	}
}

func TestManifestCacheVODHit(t *testing.T) {
	mc := newManifestCache(64, time.Minute)
	mc.put("videos/1/master.m3u8", manifestCacheEntry{
		transformed: []byte("#EXTM3U\n"),
		raw:         []byte("raw"),
	})
	entry, ok := mc.get("videos/1/master.m3u8")
	if !ok || string(entry.transformed) != "#EXTM3U\n" {
		t.Fatal("expected cache hit")
	}
}

func TestSIDLimiterShards(t *testing.T) {
	l := newSIDLimiter(1000, 10)
	if !l.Allow("sid-a") || !l.Allow("sid-b") {
		t.Fatal("expected initial allows")
	}
	for i := 0; i < 12; i++ {
		l.Allow("sid-a")
	}
	if l.Allow("sid-b") {
	} else {
		t.Fatal("unrelated sid should retain its own bucket")
	}
}
