package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const sessionCacheTTL = 4 * time.Second

// Session is stored in Redis by Laravel when minting playback URLs.
type Session struct {
	Kind      string `json:"kind"` // vod | live
	ID        string `json:"id"`
	Prefix    string `json:"prefix"`
	Root      string `json:"root,omitempty"`
	KeyHex    string `json:"key_hex,omitempty"`
	Crypto    string `json:"crypto,omitempty"`
	CreatedAt int64  `json:"created_at"`

	UserID    string `json:"user_id,omitempty"`
	TenantID  string `json:"tenant_id,omitempty"`
	LinkID    string `json:"link_id,omitempty"`
	UserEpoch int64  `json:"user_epoch"`
	LinkEpoch int64  `json:"link_epoch"`
}

type cachedEntry struct {
	sess      *Session
	userEpoch int64
	linkEpoch int64
	expiresAt time.Time
}

func (s *Session) storageObjectPath(objectPath string) string {
	if s == nil || s.Root == "" {
		return objectPath
	}
	prefix := normalizePrefix(s.Prefix)
	root := normalizePrefix(s.Root)
	if prefix == "" || !strings.HasPrefix(objectPath, prefix) {
		return objectPath
	}
	return root + strings.TrimPrefix(objectPath, prefix)
}

type Validator struct {
	rdb           *redis.Client
	signingSecret []byte
	sessionPrefix string
	maxSessionAge time.Duration

	cacheMu sync.RWMutex
	cache   map[string]cachedEntry
}

func newValidator(rdb *redis.Client, signingSecret, sessionPrefix string, maxSessionAge time.Duration) *Validator {
	return &Validator{
		rdb:           rdb,
		signingSecret: []byte(signingSecret),
		sessionPrefix: sessionPrefix,
		maxSessionAge: maxSessionAge,
		cache:         make(map[string]cachedEntry),
	}
}

func (v *Validator) Sign(sid string) string {
	mac := hmac.New(sha256.New, v.signingSecret)
	mac.Write([]byte(sid))
	return hex.EncodeToString(mac.Sum(nil))
}

func (v *Validator) ValidSig(sid, sig string) bool {
	expected := v.Sign(sid)
	return subtle.ConstantTimeCompare([]byte(strings.ToLower(sig)), []byte(strings.ToLower(expected))) == 1
}

func (v *Validator) Load(ctx context.Context, sid string) (*Session, error) {
	entry, err := v.loadEntry(ctx, sid)
	if err != nil {
		return nil, err
	}
	return entry.sess, nil
}

func (v *Validator) loadEntry(ctx context.Context, sid string) (cachedEntry, error) {
	now := time.Now()

	v.cacheMu.RLock()
	if c, ok := v.cache[sid]; ok && now.Before(c.expiresAt) {
		v.cacheMu.RUnlock()
		return c, nil
	}
	stale, hasStale := v.cache[sid]
	v.cacheMu.RUnlock()

	entry, err := v.fetchFromRedis(ctx, sid)
	if err != nil {
		if hasStale {
			return stale, nil
		}
		return cachedEntry{}, err
	}

	entry.expiresAt = now.Add(sessionCacheTTL)

	v.cacheMu.Lock()
	v.cache[sid] = entry
	v.cacheMu.Unlock()

	return entry, nil
}

func (v *Validator) fetchFromRedis(ctx context.Context, sid string) (cachedEntry, error) {
	raw, err := v.rdb.Get(ctx, v.sessionPrefix+sid).Bytes()
	if err == redis.Nil {
		return cachedEntry{}, fmt.Errorf("session not found or expired")
	}
	if err != nil {
		return cachedEntry{}, err
	}

	var s Session
	if err := json.Unmarshal(raw, &s); err != nil {
		return cachedEntry{}, fmt.Errorf("invalid session payload")
	}
	s.Prefix = normalizePrefix(s.Prefix)
	if s.Root != "" {
		s.Root = normalizePrefix(s.Root)
	}

	entry := cachedEntry{sess: &s}

	pipe := v.rdb.Pipeline()
	var userCmd, linkCmd *redis.StringCmd
	if s.UserID != "" {
		userCmd = pipe.Get(ctx, "user_epoch:"+s.UserID)
	}
	if s.LinkID != "" {
		linkCmd = pipe.Get(ctx, "link_epoch:"+s.LinkID)
	}
	if userCmd != nil || linkCmd != nil {
		if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
			return cachedEntry{}, err
		}
	}
	if userCmd != nil {
		entry.userEpoch = parseEpoch(userCmd.Val())
	}
	if linkCmd != nil {
		entry.linkEpoch = parseEpoch(linkCmd.Val())
	}

	return entry, nil
}

func parseEpoch(val string) int64 {
	if val == "" {
		return 0
	}
	n, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func (v *Validator) checkEpochs(entry cachedEntry) error {
	if entry.sess.UserID != "" && entry.userEpoch > entry.sess.UserEpoch {
		return fmt.Errorf("session revoked")
	}
	if entry.sess.LinkID != "" && entry.linkEpoch > entry.sess.LinkEpoch {
		return fmt.Errorf("session revoked")
	}
	return nil
}

// Authorize checks HMAC, loads session, enforces max age, epoch, and path prefix.
func (v *Validator) Authorize(ctx context.Context, sid, sig, objectPath string) (*Session, error) {
	if sid == "" || sig == "" {
		return nil, fmt.Errorf("missing credentials")
	}
	if !v.ValidSig(sid, sig) {
		return nil, fmt.Errorf("invalid signature")
	}

	entry, err := v.loadEntry(ctx, sid)
	if err != nil {
		return nil, err
	}
	sess := entry.sess

	if v.maxSessionAge > 0 && sess.CreatedAt > 0 {
		age := time.Now().Unix() - sess.CreatedAt
		if age > int64(v.maxSessionAge.Seconds()) {
			return nil, fmt.Errorf("session exceeded max age")
		}
	}
	if err := v.checkEpochs(entry); err != nil {
		return nil, err
	}

	clean, err := cleanObjectPath(objectPath)
	if err != nil {
		return nil, err
	}
	if !pathUnderPrefix(clean, sess.Prefix) {
		return nil, fmt.Errorf("path outside session prefix")
	}
	return sess, nil
}

func (s *Session) shouldDecrypt() bool {
	if s.KeyHex == "" || s.Kind == "live" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(s.Crypto)) {
	case "", "aes128-cbc":
		return true
	default:
		return false
	}
}

func normalizePrefix(p string) string {
	p = strings.TrimLeft(p, "/")
	if p != "" && !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

func cleanObjectPath(p string) (string, error) {
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return "", fmt.Errorf("empty path")
	}
	if strings.Contains(p, "\x00") {
		return "", fmt.Errorf("invalid path")
	}
	cleaned := path.Clean("/" + p)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path traversal")
	}
	return cleaned, nil
}

func pathUnderPrefix(objectPath, prefix string) bool {
	prefix = normalizePrefix(prefix)
	if prefix == "" {
		return false
	}
	return objectPath == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(objectPath, prefix)
}
