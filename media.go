package main

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"path"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	cacheControlNoStore      = "no-store"
	cacheControlVODImmutable = "public, max-age=31536000, immutable"
	cacheControlLiveSeg      = "private, max-age=3"
	cacheControlStatic       = "public, max-age=86400"
)

type Handler struct {
	auth         *Validator
	store        *Store
	rdbPing      func() error
	limiter      *sidLimiter
	manifests    *manifestCache
	playlistLoad singleflight.Group
}

func newHandler(v *Validator, store *Store, cacheMax int, cacheTTL time.Duration, limiter *sidLimiter, rdbPing func() error) *Handler {
	return &Handler{
		auth:      v,
		store:     store,
		rdbPing:   rdbPing,
		limiter:   limiter,
		manifests: newManifestCache(cacheMax, cacheTTL),
	}
}

func (h *Handler) Healthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (h *Handler) Readyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	if h.rdbPing != nil {
		if err := h.rdbPing(); err != nil {
			http.Error(w, "redis unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (h *Handler) ServeMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/v/")
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 3 {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	sid, sig, objectPath := parts[0], parts[1], parts[2]

	if h.limiter != nil && !h.limiter.Allow(sid) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}

	sess, err := h.auth.Authorize(r.Context(), sid, sig, objectPath)
	if err != nil {
		userID, linkID := "", ""
		if sess != nil {
			userID = sess.UserID
			linkID = sess.LinkID
		}
		log.Printf("auth deny sid=%s user=%s link=%s reason=%q ip=%s path=%s ua=%q",
			sidPrefix(sid), userID, linkID, err.Error(), clientIP(r), objectPath, r.UserAgent())
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	ext := strings.ToLower(path.Ext(objectPath))
	switch ext {
	case ".m3u8":
		h.servePlaylist(w, r, objectPath, sess)
	case ".mpd":
		h.serveDashManifest(w, r, objectPath, sess)
	case ".m4s", ".ts":
		h.serveSegment(w, r, objectPath, sess)
	default:
		h.serveStatic(w, r, objectPath, sess)
	}
}

func (h *Handler) servePlaylist(w http.ResponseWriter, r *http.Request, objectPath string, sess *Session) {
	if sess.Kind == "vod" {
		if entry, ok := h.manifests.get(objectPath); ok && len(entry.transformed) > 0 {
			writePlaylistResponse(w, r, objectPath, entry.transformed)
			return
		}
	}

	storagePath := sess.storageObjectPath(objectPath)
	data, err := h.store.ReadAll(storagePath)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	transformed, keyInfo, segmentSeq := parsePlaylistData(data)
	h.cacheManifestEntry(objectPath, data, transformed, keyInfo, segmentSeq)

	writePlaylistResponse(w, r, objectPath, transformed)
}

func writePlaylistResponse(w http.ResponseWriter, r *http.Request, objectPath string, out []byte) {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", cacheControlNoStore)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	http.ServeContent(w, r, path.Base(objectPath), time.Time{}, bytes.NewReader(out))
}

func (h *Handler) serveDashManifest(w http.ResponseWriter, r *http.Request, objectPath string, sess *Session) {
	if sess.Kind == "vod" {
		if entry, ok := h.manifests.get(objectPath); ok && len(entry.raw) > 0 {
			w.Header().Set("Content-Type", "application/dash+xml")
			w.Header().Set("Cache-Control", dashManifestCacheControl(sess))
			w.Header().Set("Access-Control-Allow-Origin", "*")
			http.ServeContent(w, r, path.Base(objectPath), time.Time{}, bytes.NewReader(entry.raw))
			return
		}
	}

	storagePath := sess.storageObjectPath(objectPath)
	data, err := h.store.ReadAll(storagePath)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	h.manifests.put(objectPath, manifestCacheEntry{raw: data})

	w.Header().Set("Content-Type", "application/dash+xml")
	w.Header().Set("Cache-Control", dashManifestCacheControl(sess))
	w.Header().Set("Access-Control-Allow-Origin", "*")
	http.ServeContent(w, r, path.Base(objectPath), time.Time{}, bytes.NewReader(data))
}

func dashManifestCacheControl(sess *Session) string {
	if sess != nil && sess.Kind == "live" {
		return cacheControlNoStore
	}
	return cacheControlVODImmutable
}

func (h *Handler) serveSegment(w http.ResponseWriter, r *http.Request, objectPath string, sess *Session) {
	storagePath := sess.storageObjectPath(objectPath)
	ctype := "video/mp2t"
	if strings.HasSuffix(strings.ToLower(objectPath), ".m4s") {
		ctype = "video/iso.segment"
	}

	if sess.shouldDecrypt() {
		data, err := h.store.ReadAll(storagePath)
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		decrypted, derr := h.tryDecrypt(objectPath, data, sess.KeyHex)
		if derr != nil {
			log.Printf("decrypt %s: %v", storagePath, derr)
			if len(data)%16 == 0 {
				http.Error(w, "decrypt failed", http.StatusInternalServerError)
				return
			}
		} else {
			data = decrypted
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", segmentCacheControl(sess))
		w.Header().Set("Access-Control-Allow-Origin", "*")
		http.ServeContent(w, r, path.Base(objectPath), time.Time{}, bytes.NewReader(data))
		return
	}

	if sess.KeyHex != "" && sess.Kind != "live" && !sess.shouldDecrypt() {
		log.Printf("crypto passthrough scheme=%q path=%s", sess.Crypto, storagePath)
	}

	f, info, err := h.store.Open(storagePath)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", segmentCacheControl(sess))
	w.Header().Set("Access-Control-Allow-Origin", "*")
	http.ServeContent(w, r, path.Base(objectPath), info.ModTime, f)
}

func segmentCacheControl(sess *Session) string {
	if sess != nil && sess.Kind == "live" {
		return cacheControlLiveSeg
	}
	return cacheControlVODImmutable
}

func (h *Handler) tryDecrypt(objectPath string, data []byte, keyHex string) ([]byte, error) {
	key, err := keyFromHex(keyHex)
	if err != nil {
		return nil, err
	}
	iv := h.resolveIV(objectPath)
	return decryptAES128CBC(data, key, iv)
}

func (h *Handler) resolveIV(objectPath string) []byte {
	dir := path.Dir(objectPath)
	if dir == "." {
		dir = ""
	}
	segName := path.Base(objectPath)

	entry, ok := h.playlistForDir(dir)
	if !ok {
		if loaded, loadOK := h.loadAndCachePlaylist(dir); loadOK {
			entry = loaded
			ok = true
		}
	}

	if ok && entry.key.HasIV {
		return entry.key.IV
	}
	if ok {
		if seq, _, found := segmentIndex(entry.raw, segName, entry.segmentSeq); found {
			return sequenceIV(seq)
		}
	}
	return make([]byte, 16)
}

func (h *Handler) playlistForDir(dir string) (manifestCacheEntry, bool) {
	entry, _, ok := h.manifests.findInDir(dir)
	return entry, ok
}

func (h *Handler) loadAndCachePlaylist(dir string) (manifestCacheEntry, bool) {
	v, err, _ := h.playlistLoad.Do(dir, func() (interface{}, error) {
		playlistPath := h.discoverPlaylist(dir)
		if playlistPath == "" {
			return manifestCacheEntry{}, fmt.Errorf("no playlist")
		}
		if entry, ok := h.manifests.get(playlistPath); ok {
			return entry, nil
		}
		raw, err := h.store.ReadAll(playlistPath)
		if err != nil {
			return manifestCacheEntry{}, err
		}
		transformed, keyInfo, segmentSeq := parsePlaylistData(raw)
		entry := h.cacheManifestEntry(playlistPath, raw, transformed, keyInfo, segmentSeq)
		return entry, nil
	})
	if err != nil {
		return manifestCacheEntry{}, false
	}
	return v.(manifestCacheEntry), true
}

func (h *Handler) cacheManifestEntry(objectPath string, raw, transformed []byte, keyInfo KeyInfo, segmentSeq map[string]int) manifestCacheEntry {
	entry := manifestCacheEntry{
		key:         keyInfo,
		raw:         raw,
		transformed: transformed,
		segmentSeq:  segmentSeq,
	}
	h.manifests.put(objectPath, entry)
	return entry
}

func objectDir(objectPath string) string {
	d := path.Dir(objectPath)
	if d == "." {
		return ""
	}
	return d
}

func joinObject(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func (h *Handler) discoverPlaylist(dir string) string {
	names, err := h.store.ListM3U8(dir)
	if err != nil || len(names) == 0 {
		return ""
	}
	prefer := joinObject(dir, "media.m3u8")
	for _, n := range names {
		if n == prefer {
			return n
		}
	}
	if len(names) == 1 {
		return names[0]
	}
	for _, n := range names {
		base := path.Base(n)
		if !strings.EqualFold(base, "master.m3u8") {
			return n
		}
	}
	return names[0]
}

func (h *Handler) serveStatic(w http.ResponseWriter, r *http.Request, objectPath string, sess *Session) {
	f, info, err := h.store.Open(sess.storageObjectPath(objectPath))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer f.Close()

	cc := cacheControlStatic
	if sess != nil && sess.Kind == "live" {
		cc = cacheControlNoStore
	} else if isImmutableAsset(objectPath) {
		cc = cacheControlVODImmutable
	}

	w.Header().Set("Content-Type", contentType(objectPath))
	w.Header().Set("Cache-Control", cc)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	http.ServeContent(w, r, path.Base(objectPath), info.ModTime, f)
}

func isImmutableAsset(objectPath string) bool {
	ext := strings.ToLower(path.Ext(objectPath))
	switch ext {
	case ".mp4", ".jpg", ".jpeg", ".png", ".webp", ".vtt":
		return true
	default:
		return false
	}
}

func contentType(objectPath string) string {
	switch strings.ToLower(path.Ext(objectPath)) {
	case ".mpd":
		return "application/dash+xml"
	case ".mp4":
		return "video/mp4"
	case ".vtt":
		return "text/vtt"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".m4s":
		return "video/iso.segment"
	default:
		return "application/octet-stream"
	}
}

func sidPrefix(sid string) string {
	if len(sid) <= 8 {
		return sid
	}
	return sid[:8]
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i >= 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return xri
	}
	return r.RemoteAddr
}
