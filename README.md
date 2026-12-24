# Auralis-Server

A lightweight, self-hosted Music Player alternative backend written in Go. Auralis-Server proxies InnerTube APIs using your browser cookie, transcodes audio on the fly via `yt-dlp` and `ffmpeg` into seekable Opus (Ogg) files, and manages a smart LFU/LRU disk cache backed by SQLite.

## Features

- **Dual-Mode InnerTube Proxy**: Switch between YouTube Music (`mode=music`) and standard YouTube (`mode=youtube`) on home feeds, search, library playlists, and queues using one account cookie.
- **Seekable Opus Streaming & Prefetching**: Transcodes audio to Ogg Opus with full `Content-Length` and HTTP `Range` support for instant seeking, plus an optional `?live=1` chunked pipe mode and background track prefetching (`/api/v1/prepare/{id}`).
- **Smart Disk Cache & Eviction**: Tracks start in a 1-hour warm cache (`/cache/warm`) and are promoted to permanent storage (`/cache/audio`) once global plays hit `CACHE_THRESHOLD`. Eviction ranks tracks by `play_count / (1 + days_since_last_access)` and trims the cache down to 90% of configured limits.
- **Phone-to-Desktop Pairing**: Pair a mobile client without typing cookies on a phone. start a 6-digit pairing session on the device, paste your YouTube cookie at `/pair` from a desktop browser, and poll for the issued bearer token.
- **Local Library State**: SQLite-backed users, local playlists (with reordering), listening history, and user preferences, plus the ability to create real YouTube playlists directly from the API.
- **Rotating Logs**: Writes human-readable logs to stdout and structured JSON logs to `/cache/logs/server.log` (10 MB × 5 rotation).

## Quick Start

### Docker Compose

1. Update `REGISTRATION_KEY` in `docker-compose.yml` to a strong secret.
2. Build and start the container:

```bash
docker compose up -d --build
```

The server listens on port `8080` and persists state in `./data` and cached audio/logs in `./cache`.

### Bare Metal

Requires Go 1.22+, `ffmpeg`, and `yt-dlp` available in `PATH`:

```bash
go mod tidy
go build -o auralis-server .
REGISTRATION_KEY=your-secret ./auralis-server
```

## Getting Your YouTube Cookie

1. Open `https://music.youtube.com` in a desktop browser while signed in.
2. Open DevTools (`F12`) → **Network** tab and reload the page.
3. Select any request to `music.youtube.com/youtubei/v1/...` and copy the full `Cookie` request header.
4. Make sure the header includes `SAPISID` or `__Secure-3PAPISID`. When cookies expire, refresh them via `PUT /api/v1/auth/cookie` or the `/pair` re-authentication flow.

## Quick Test

```bash
# Register a user
curl -X POST http://localhost:8080/api/v1/auth/register \
  -H 'Content-Type: application/json' \
  -H 'X-Registration-Key: your-secret' \
  -d '{"username":"me","cookie":"<paste Cookie header>"}'
# -> {"token":"ytm_..."}

T="ytm_..."

# Browse home feed and search
curl -H "Authorization: Bearer $T" http://localhost:8080/api/v1/home
curl -H "Authorization: Bearer $T" "http://localhost:8080/api/v1/search?q=daft+punk&filter=songs"

# Stream or download a track (Ogg Opus)
curl -H "Authorization: Bearer $T" http://localhost:8080/api/v1/stream/dQw4w9WgXcQ -o song.opus
```

## API Reference

All endpoints except `/healthz`, `/api/v1/auth/register`, and `/pair*` require `Authorization: Bearer <token>`.

### System & Auth

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/healthz` | Health check (`ok`) |
| `POST` | `/api/v1/auth/register` | Register `{username, cookie}`; requires `X-Registration-Key` if configured |
| `PUT` | `/api/v1/auth/cookie` | Update `{cookie}` for the authenticated user |
| `POST` | `/api/v1/pair/start` | Start a 10-minute pairing session (`{username}`; uses bearer token for re-auth or `X-Registration-Key` for new users) |
| `GET` | `/pair` | Browser page for submitting a 6-digit pairing code and cookie |
| `POST` | `/pair/submit` | Submit `{code, cookie}` from the pairing page |
| `GET` | `/api/v1/pair/status?code=&secret=` | Poll pairing status (`pending` or `done` with issued `token`) |

### YouTube / YouTube Music Proxy

Add `?mode=music` (default) or `?mode=youtube` to switch client identity.

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/api/v1/home` | Personalized home feed and mixes |
| `GET` | `/api/v1/search?q=&filter=` | Search catalog (`filter=songs` or `filter=videos` restricts to primary media) |
| `GET` | `/api/v1/library/playlists` | User's YouTube / YouTube Music library playlists |
| `GET` | `/api/v1/ytplaylist/{id}` | Tracks of a YouTube playlist, album, channel, or radio mix (`RD...`) |
| `GET` | `/api/v1/queue?videoId=&playlistId=` | Up-next queue or auto-mix radio |
| `POST` | `/api/v1/ytplaylists` | Create a playlist on YouTube (`{title, privacy, videoIds, mode}`, default `PRIVATE`, max 200 tracks) |

### Audio Streaming & Caching

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/api/v1/stream/{id}` | Seekable Opus/Ogg stream (`Content-Length` + `Range`); append `?live=1` for instant chunked streaming |
| `GET` | `/api/v1/download/{id}` | Full Opus/Ogg file with `Content-Disposition: attachment` |
| `POST` | `/api/v1/prepare/{id}` | Prefetch and transcode a track in the background into `/cache/warm` (`202 Accepted`) |
| `POST` | `/api/v1/played/{id}` | Report a completed listen to increment play counts and trigger cache promotion (`204 No Content`) |

### Local Playlists, History & Preferences

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/api/v1/playlists` | List user's local playlists |
| `POST` | `/api/v1/playlists` | Create a local playlist (`{name, tracks?}`, max 1000 tracks) |
| `GET` | `/api/v1/playlists/{id}` | Get tracks in a local playlist |
| `DELETE` | `/api/v1/playlists/{id}` | Delete a local playlist |
| `POST` | `/api/v1/playlists/{id}/tracks` | Add `{videoId, title, artist}` to a local playlist |
| `DELETE` | `/api/v1/playlists/{id}/tracks/{videoId}` | Remove a track from a local playlist |
| `PUT` | `/api/v1/playlists/{id}/order` | Reorder tracks (`{videoIds}`) |
| `POST` | `/api/v1/history` | Record `{videoId, title, artist}` in listening history |
| `GET` | `/api/v1/history?limit=` | Fetch recent listening history (default `100`, max `500`) |
| `GET` | `/api/v1/preferences` | Fetch user preferences map |
| `PUT` | `/api/v1/preferences` | Upsert key-value preferences map |

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `PORT` | `8080` | HTTP listen port |
| `DATA_DIR` | `./data` (`/data` in Docker) | Directory for `sqlite.db` |
| `CACHE_DIR` | `./cache` (`/cache` in Docker) | Root directory for `audio/`, `warm/`, `tmp/`, and `logs/` |
| `REGISTRATION_KEY` | *(empty)* | Required `X-Registration-Key` header for new user registration; open if unset |
| `CACHE_THRESHOLD` | `3` | Global completed plays required before promoting a track to permanent cache |
| `MAX_CACHE_GB` | `20` | Maximum permanent audio cache size in GiB |
| `MAX_CACHE_TRACKS` | `5000` | Maximum number of cached tracks |
| `EVICT_INTERVAL` | `10m` | Interval for cache eviction and `/cache/warm` cleanup |
| `OPUS_BITRATE` | `96k` | Target VBR Opus bitrate passed to `ffmpeg` |
| `MAX_TRANSCODES` | `4` | Maximum concurrent `yt-dlp` → `ffmpeg` transcode pipelines |
| `LOG_LEVEL` | `info` | Logging verbosity (`debug`, `info`, `warn`, `error`) |
| `YTDLP_PATH` | `yt-dlp` | Path to the `yt-dlp` binary |
| `FFMPEG_PATH` | `ffmpeg` | Path to the `ffmpeg` binary |
| `YTDLP_EXTRA_ARGS` | *(empty)* | Whitespace-separated extra flags forwarded to `yt-dlp` (e.g., cookies or proxy flags) |

## Notes

- Auralis-Server uses unofficial YouTube / YouTube Music InnerTube endpoints with cookie authentication. Upstream response schema changes may occasionally require parser adjustments, and keeping `yt-dlp` up to date is strongly recommended.
- Concurrent requests for the same uncached track share a single transcode job, and temporary `.part` files left behind after an unexpected shutdown are cleaned up automatically on startup.
