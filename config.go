package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr        string
	SigningSecret     string
	RedisAddr         string
	RedisPassword     string
	RedisDB           int
	SessionPrefix     string
	VODRoot           string
	LiveRoot          string
	PublicBaseURL     string
	MaxSessionAge     time.Duration
	PlaylistCacheMax  int
	PlaylistCacheTTL  time.Duration
	RateLimitPerSec   float64
	RateLimitBurst    int
}

func loadConfig() (*Config, error) {
	cfg := &Config{
		ListenAddr:       env("EDGE_LISTEN", ":8080"),
		SigningSecret:    env("EDGE_SIGNING_SECRET", ""),
		RedisAddr:        env("EDGE_REDIS_ADDR", env("REDIS_HOST", "127.0.0.1")+":"+env("REDIS_PORT", "6379")),
		RedisPassword:    env("EDGE_REDIS_PASSWORD", env("REDIS_PASSWORD", "")),
		RedisDB:          envInt("EDGE_REDIS_DB", 0),
		SessionPrefix:    env("EDGE_SESSION_PREFIX", "edge:play:"),
		VODRoot:          env("EDGE_VOD_ROOT", "/media/vod"),
		LiveRoot:         env("EDGE_LIVE_ROOT", "/media/live"),
		PublicBaseURL:    strings.TrimRight(env("EDGE_PUBLIC_BASE_URL", ""), "/"),
		// MaxSessionAge should match Laravel session_ttl_vod/live (edge.php). Redis TTL is the primary expiry.
		MaxSessionAge:    maxSessionAgeFromTTL(envDuration("EDGE_SESSION_TTL_VOD", 2*time.Hour), envDuration("EDGE_SESSION_TTL_LIVE", 6*time.Hour), envDuration("EDGE_SESSION_MAX_AGE", 0)),
		PlaylistCacheMax: envInt("EDGE_PLAYLIST_CACHE_MAX", 1024),
		PlaylistCacheTTL: envDuration("EDGE_PLAYLIST_CACHE_TTL", 5*time.Minute),
		RateLimitPerSec:  envFloat("EDGE_RATE_LIMIT_PER_SEC", 60),
		RateLimitBurst:   envInt("EDGE_RATE_LIMIT_BURST", 120),
	}

	if cfg.SigningSecret == "" {
		return nil, fmt.Errorf("EDGE_SIGNING_SECRET is required")
	}
	if cfg.VODRoot == "" && cfg.LiveRoot == "" {
		return nil, fmt.Errorf("at least one of EDGE_VOD_ROOT or EDGE_LIVE_ROOT is required")
	}
	if cfg.PlaylistCacheMax < 1 {
		cfg.PlaylistCacheMax = 1024
	}
	if cfg.PlaylistCacheTTL < time.Second {
		cfg.PlaylistCacheTTL = 5 * time.Minute
	}

	return cfg, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func envFloat(key string, fallback float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return n
}

func maxSessionAgeFromTTL(vodTTL, liveTTL, override time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	if vodTTL > liveTTL {
		return vodTTL
	}
	return liveTTL
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return fallback
}
