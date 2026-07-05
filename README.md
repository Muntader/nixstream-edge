# nixstream-edge

Go media origin for [NixStream](https://github.com/Muntader/nixstream). HLS, DASH (MPD), images, thumbnail VTT/sprites, and live HLS, signed URLs only, backed by Redis sessions. VOD HLS segments are AES-128 encrypted at package time; edge decrypts for authorized sessions.

Go 1.22+ · [github.com/muntader/nixstream-edge](https://github.com/muntader/nixstream-edge)

Single `main` package:

```
main.go  config.go  auth.go  storage.go  hls.go  crypto.go  media.go  ratelimit.go
```

## Requirements

- Shared Redis with Laravel (`EDGE_SESSION_PREFIX`, default `edge:play:`)
- Same `EDGE_SIGNING_SECRET` as Laravel
- Private media volumes (not exposed by nginx)

## URLs

```
GET /v/{sid}/{sig}/{object_path}
GET /healthz
GET /readyz
```

Laravel mints `sid` in Redis. Relative playlist URIs keep the `/v/{sid}/{sig}/` prefix.

## Environment

| Variable | Description |
|----------|-------------|
| `EDGE_LISTEN` | Listen address (default `:8080`) |
| `EDGE_SIGNING_SECRET` | HMAC secret (required) |
| `EDGE_REDIS_ADDR` | `host:port` |
| `EDGE_SESSION_MAX_AGE` | Max session age (defaults to max of VOD/live TTLs; e.g. `24h`) |
| `EDGE_SESSION_TTL_VOD` | Match Laravel `EDGE_SESSION_TTL_VOD` (default `7200`) |
| `EDGE_SESSION_TTL_LIVE` | Match Laravel `EDGE_SESSION_TTL_LIVE` (default `21600`) |
| `EDGE_PLAYLIST_CACHE_MAX` | Max cached playlists (default `1024`) |
| `EDGE_PLAYLIST_CACHE_TTL` | Playlist cache TTL (default `5m`) |
| `EDGE_RATE_LIMIT_PER_SEC` | Per-sid rate (default `60`) |
| `EDGE_RATE_LIMIT_BURST` | Per-sid burst (default `120`) |
| `EDGE_VOD_ROOT` | Private VOD root |
| `EDGE_LIVE_ROOT` | Private live root |

## Crypto

Session field `crypto` (optional):

- `aes128-cbc` or empty + `key_hex`: AES-128-CBC decrypt (VOD default)
- `none` / `cenc-passthrough` / other: pass through

Not supported yet: multiple `EXT-X-KEY` (rotation) and `EXT-X-BYTERANGE` playlists. First key/IV only; logs a warning on rotation.

## Caching

| Resource | VOD | Live |
|----------|-----|------|
| HLS playlist (`.m3u8`) | `no-store` | `no-store` |
| DASH manifest (`.mpd`) | `public, immutable` | `no-store` |
| Segments (`.ts`/`.m4s`) | `public, immutable` | `private, max-age=3` |

Range requests and conditional GET via `http.ServeContent`.

## Docker

Ships with [nixstream/install.sh](https://github.com/Muntader/nixstream) / `docker-compose.yml`. Healthcheck: `/readyz`. Local disk needs edge for AES-128 + signed URLs. Image: `muntader/nixstream-edge`.

Rate limiting is per instance, not cluster-wide.

## Sessions

- In-process session cache (~4s) to cut Redis round trips on segment requests
- Bearer mode (default): signed URL is enough until TTL
- Auth mode (`edge_require_user_auth`): sessions carry `user_id` or `link_id` + epoch; edge checks `user_epoch:{id}` / `link_epoch:{id}` in Redis

Mint caches reuse sessions within TTL. Live mint keys are indexed for invalidation when a stream stops.

## Build

```bash
go build -o edge .
```
