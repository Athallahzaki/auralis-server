package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type ctxKey struct{}

type User struct {
	ID     int64
	Name   string
	Cookie string
}

var (
	usernameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{2,32}$`)
	browseIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{2,80}$`)
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		jsonErr(w, 400, "invalid JSON body")
		return false
	}
	return true
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func userFrom(r *http.Request) User { u, _ := r.Context().Value(ctxKey{}).(User); return u }

func (s *Server) lookupTokenUser(tok string) (User, bool) {
	if tok == "" {
		return User{}, false
	}
	h := hashToken(tok)
	var u User
	err := s.db.QueryRow(`SELECT u.id, u.username, u.yt_cookie FROM sessions s
		JOIN users u ON u.id = s.user_id WHERE s.token_hash=?`, h).Scan(&u.ID, &u.Name, &u.Cookie)
	if err == nil {
		return u, true
	}
	// Backwards compatibility with legacy single-token users table rows.
	err = s.db.QueryRow(`SELECT id, username, yt_cookie FROM users WHERE token_hash=?`, h).
		Scan(&u.ID, &u.Name, &u.Cookie)
	return u, err == nil
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if tok == "" {
			jsonErr(w, 401, "missing bearer token")
			return
		}
		u, ok := s.lookupTokenUser(tok)
		if !ok {
			jsonErr(w, 401, "invalid token")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	}
}

func validCookie(c string) bool {
	return !strings.ContainsAny(c, "\r\n") && sapisid(c) != ""
}

// ---- auth ----

func (s *Server) issueSession(userID int64) (string, error) {
	b := make([]byte, 32)
	rand.Read(b)
	token := "ytm_" + hex.EncodeToString(b)
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash, user_id, created_at) VALUES(?,?,?)`,
		hashToken(token), userID, time.Now().Unix())
	return token, err
}

func sanitizeUsername(candidates ...string) string {
	for _, raw := range candidates {
		raw = strings.TrimPrefix(strings.TrimSpace(raw), "@")
		var sb strings.Builder
		for _, r := range raw {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
				sb.WriteRune(r)
			}
		}
		c := sb.String()
		if len(c) > 26 {
			c = c[:26]
		}
		if len(c) >= 2 {
			return c
		}
	}
	return "user_" + randHex(3)
}

func (s *Server) validRegKey(key string) bool {
	return s.cfg.RegKey == "" || subtle.ConstantTimeCompare([]byte(key), []byte(s.cfg.RegKey)) == 1
}

// authenticateWithGoogle verifies the YouTube cookie, finds or creates the
// matching Google-backed user, refreshes their stored cookie, and issues a new
// session token. Returning users never trigger "username already exists".
func (s *Server) authenticateWithGoogle(ctx context.Context, cookie, requestedUsername, regKey string) (token, username string, created bool, code int, errMsg string) {
	if !validCookie(cookie) {
		return "", "", false, 400, "cookie must be the full Cookie header from music.youtube.com (needs SAPISID)"
	}
	acc, err := s.ytm.Account(ctx, cookie)
	if err != nil {
		slog.Warn("google account verification failed", "err", err)
		return "", "", false, 401, "could not verify Google account (cookie may be expired or signed out)"
	}

	// 1. Existing user matched by verified Google account ID.
	var uid int64
	var existingName string
	err = s.db.QueryRow(`SELECT id, username FROM users WHERE google_id=?`, acc.GoogleID).Scan(&uid, &existingName)
	if err == nil {
		if _, err := s.db.Exec(`UPDATE users SET yt_cookie=? WHERE id=?`, cookie, uid); err != nil {
			return "", "", false, 500, "db error"
		}
		tok, err := s.issueSession(uid)
		if err != nil {
			return "", "", false, 500, "db error"
		}
		slog.Info("user signed in via Google account", "user", existingName)
		return tok, existingName, false, 200, ""
	}

	// 2. Legacy upgrade: if an existing user with the requested username has no
	// google_id yet and the registration key (if configured) matches, link it.
	if requestedUsername != "" && s.validRegKey(regKey) {
		var legacyID int64
		var legacyGID string
		err := s.db.QueryRow(`SELECT id, COALESCE(google_id, '') FROM users WHERE username=?`, requestedUsername).Scan(&legacyID, &legacyGID)
		if err == nil && legacyGID == "" {
			if _, err := s.db.Exec(`UPDATE users SET google_id=?, yt_cookie=? WHERE id=?`, acc.GoogleID, cookie, legacyID); err != nil {
				return "", "", false, 500, "db error"
			}
			tok, err := s.issueSession(legacyID)
			if err != nil {
				return "", "", false, 500, "db error"
			}
			slog.Info("linked legacy user to Google account", "user", requestedUsername)
			return tok, requestedUsername, false, 200, ""
		}
	}

	// 3. Brand new user: require registration key if configured.
	if !s.validRegKey(regKey) {
		return "", "", false, 403, "bad registration key"
	}
	base := ""
	if usernameRe.MatchString(requestedUsername) {
		base = requestedUsername
	} else {
		base = sanitizeUsername(acc.Handle, acc.DisplayName)
	}
	name := base
	for attempt := 0; attempt < 5; attempt++ {
		var one int
		if s.db.QueryRow(`SELECT 1 FROM users WHERE username=?`, name).Scan(&one) != nil {
			break
		}
		name = base
		if len(name) > 25 {
			name = name[:25]
		}
		name = name + "_" + randHex(3)
	}

	b := make([]byte, 32)
	rand.Read(b)
	tok := "ytm_" + hex.EncodeToString(b)
	now := time.Now().Unix()
	res, err := s.db.Exec(`INSERT INTO users(username, token_hash, yt_cookie, created_at, google_id) VALUES(?,?,?,?,?)`,
		name, hashToken(tok), cookie, now, acc.GoogleID)
	if err != nil {
		return "", "", false, 500, "db error"
	}
	newID, _ := res.LastInsertId()
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO sessions(token_hash, user_id, created_at) VALUES(?,?,?)`, hashToken(tok), newID, now)
	slog.Info("user registered via Google account", "user", name)
	return tok, name, true, 201, ""
}

func (s *Server) handleGoogleAuth(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Cookie   string `json:"cookie"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	tok, name, created, code, errMsg := s.authenticateWithGoogle(
		r.Context(), in.Cookie, strings.TrimSpace(in.Username), r.Header.Get("X-Registration-Key"))
	if errMsg != "" {
		jsonErr(w, code, errMsg)
		return
	}
	writeJSON(w, code, map[string]any{"token": tok, "username": name, "created": created})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleAuth(w, r)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok != "" {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, hashToken(tok))
	}
	w.WriteHeader(204)
}

func (s *Server) handleUpdateCookie(w http.ResponseWriter, r *http.Request) {
	var in struct{ Cookie string }
	if !readJSON(w, r, &in) {
		return
	}
	if !validCookie(in.Cookie) {
		jsonErr(w, 400, "invalid cookie")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET yt_cookie=? WHERE id=?`, in.Cookie, userFrom(r).ID); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- YouTube Music proxy ----

type badRequestError string

func (e badRequestError) Error() string { return string(e) }

func (s *Server) ytmHandler(f func(r *http.Request, u User) ([]Section, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		secs, err := f(r, userFrom(r))
		if err != nil {
			var bad badRequestError
			if errors.As(err, &bad) {
				jsonErr(w, 400, bad.Error())
				return
			}
			slog.Error("youtube music request failed", "path", r.URL.Path, "err", err)
			jsonErr(w, 502, "youtube music request failed (cookie may have expired)")
			return
		}
		writeJSON(w, 200, map[string]any{"sections": secs})
	}
}

var localeTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{2,10}$`)

func ytCtx(r *http.Request) context.Context {
	hl := strings.TrimSpace(r.Header.Get("X-YT-HL"))
	if hl == "" {
		hl = strings.TrimSpace(r.URL.Query().Get("hl"))
	}
	gl := strings.TrimSpace(r.Header.Get("X-YT-GL"))
	if gl == "" {
		gl = strings.TrimSpace(r.URL.Query().Get("gl"))
	}
	if !localeTokenRe.MatchString(hl) {
		hl = ""
	}
	if !localeTokenRe.MatchString(gl) {
		gl = ""
	}
	if hl == "" && gl == "" {
		return r.Context()
	}
	return withYTLocale(r.Context(), hl, strings.ToUpper(gl))
}

func (s *Server) handleHome(r *http.Request, u User) ([]Section, error) {
	return s.ytm.Home(ytCtx(r), modeOf(r), u.Cookie)
}

func (s *Server) handleSearch(r *http.Request, u User) ([]Section, error) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return nil, nil
	}
	f := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("filter")))
	onlyPrimary := f == "songs" || f == "videos" || f == "only" || f == "1" || f == "true"
	return s.ytm.Search(ytCtx(r), modeOf(r), u.Cookie, q, onlyPrimary)
}

func (s *Server) handleLibrary(r *http.Request, u User) ([]Section, error) {
	return s.ytm.LibraryPlaylists(ytCtx(r), modeOf(r), u.Cookie)
}

func (s *Server) handleYTPlaylistHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !browseIDRe.MatchString(id) {
		jsonErr(w, 400, "invalid playlist id")
		return
	}
	seed := strings.TrimSpace(r.URL.Query().Get("videoId"))
	if seed != "" && !videoIDRe.MatchString(seed) {
		seed = ""
	}
	res, err := s.ytm.Playlist(ytCtx(r), modeOf(r), userFrom(r).Cookie, id, seed)
	if err != nil {
		slog.Error("youtube music request failed", "path", r.URL.Path, "err", err)
		jsonErr(w, 502, "youtube music request failed (cookie may have expired)")
		return
	}
	writeJSON(w, 200, res)
}

// ---- local playlists ----

func (s *Server) ownsPlaylist(r *http.Request) (int64, bool) {
	pid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, false
	}
	var one int
	err = s.db.QueryRow(`SELECT 1 FROM playlists WHERE id=? AND user_id=?`, pid, userFrom(r).ID).Scan(&one)
	return pid, err == nil
}

func (s *Server) listPlaylists(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT p.id, p.name, (SELECT COUNT(*) FROM playlist_tracks WHERE playlist_id=p.id)
		FROM playlists p WHERE user_id=? ORDER BY p.created_at DESC`, userFrom(r).ID)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var name string
		var n int
		rows.Scan(&id, &name, &n)
		out = append(out, map[string]any{"id": id, "name": name, "trackCount": n})
	}
	writeJSON(w, 200, out)
}

func (s *Server) createPlaylist(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string    `json:"name"`
		Tracks []trackIn `json:"tracks"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		jsonErr(w, 400, "name required (max 100 chars)")
		return
	}
	if len(in.Tracks) > 1000 {
		jsonErr(w, 400, "too many tracks (max 1000)")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO playlists(user_id,name,created_at) VALUES(?,?,?)`,
		userFrom(r).ID, in.Name, time.Now().Unix())
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	id, _ := res.LastInsertId()
	pos := 0
	for _, t := range in.Tracks {
		if !videoIDRe.MatchString(t.VideoID) {
			continue
		}
		if rr, err := tx.Exec(`INSERT OR IGNORE INTO playlist_tracks(playlist_id, position, video_id, title, artist) VALUES(?,?,?,?,?)`,
			id, pos, t.VideoID, t.Title, t.Artist); err == nil {
			if n, _ := rr.RowsAffected(); n > 0 {
				pos++
			}
		}
	}
	if err := tx.Commit(); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "name": in.Name, "trackCount": pos})
}

func (s *Server) getPlaylist(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.ownsPlaylist(r)
	if !ok {
		jsonErr(w, 404, "playlist not found")
		return
	}
	var name string
	if err := s.db.QueryRow(`SELECT name FROM playlists WHERE id=?`, pid).Scan(&name); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	rows, err := s.db.Query(`SELECT video_id, title, artist FROM playlist_tracks WHERE playlist_id=? ORDER BY position`, pid)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	defer rows.Close()
	tracks := []map[string]string{}
	for rows.Next() {
		var v, t, a string
		rows.Scan(&v, &t, &a)
		tracks = append(tracks, map[string]string{"videoId": v, "title": t, "artist": a})
	}
	writeJSON(w, 200, map[string]any{"id": pid, "name": name, "tracks": tracks})
}

func (s *Server) deletePlaylist(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.ownsPlaylist(r)
	if !ok {
		jsonErr(w, 404, "playlist not found")
		return
	}
	if _, err := s.db.Exec(`DELETE FROM playlists WHERE id=?`, pid); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	w.WriteHeader(204)
}

type trackIn struct {
	VideoID string `json:"videoId"`
	Title   string `json:"title"`
	Artist  string `json:"artist"`
}

func (s *Server) addTrack(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.ownsPlaylist(r)
	if !ok {
		jsonErr(w, 404, "playlist not found")
		return
	}
	var in trackIn
	if !readJSON(w, r, &in) {
		return
	}
	if !videoIDRe.MatchString(in.VideoID) {
		jsonErr(w, 400, "invalid videoId")
		return
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO playlist_tracks(playlist_id, position, video_id, title, artist)
		VALUES(?, (SELECT COALESCE(MAX(position),-1)+1 FROM playlist_tracks WHERE playlist_id=?), ?, ?, ?)`,
		pid, pid, in.VideoID, in.Title, in.Artist)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) removeTrack(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.ownsPlaylist(r)
	if !ok {
		jsonErr(w, 404, "playlist not found")
		return
	}
	if _, err := s.db.Exec(`DELETE FROM playlist_tracks WHERE playlist_id=? AND video_id=?`, pid, r.PathValue("videoId")); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	w.WriteHeader(204)
}

// ---- history & preferences ----

func (s *Server) addHistory(w http.ResponseWriter, r *http.Request) {
	var in trackIn
	if !readJSON(w, r, &in) {
		return
	}
	if !videoIDRe.MatchString(in.VideoID) {
		jsonErr(w, 400, "invalid videoId")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO history(user_id, video_id, title, artist, played_at) VALUES(?,?,?,?,?)`,
		userFrom(r).ID, in.VideoID, in.Title, in.Artist, time.Now().Unix()); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) getHistory(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT video_id, title, artist, played_at FROM history
		WHERE user_id=? ORDER BY played_at DESC, id DESC LIMIT ?`, userFrom(r).ID, limit)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var v, t, a string
		var at int64
		rows.Scan(&v, &t, &a, &at)
		out = append(out, map[string]any{"videoId": v, "title": t, "artist": a, "playedAt": at})
	}
	writeJSON(w, 200, out)
}

func (s *Server) getPrefs(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT key, value FROM preferences WHERE user_id=?`, userFrom(r).ID)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		rows.Scan(&k, &v)
		out[k] = v
	}
	writeJSON(w, 200, out)
}

func (s *Server) putPrefs(w http.ResponseWriter, r *http.Request) {
	var in map[string]string
	if !readJSON(w, r, &in) {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	defer tx.Rollback()
	for k, v := range in {
		if _, err := tx.Exec(`INSERT INTO preferences(user_id,key,value) VALUES(?,?,?)
			ON CONFLICT(user_id,key) DO UPDATE SET value=excluded.value`, userFrom(r).ID, k, v); err != nil {
			jsonErr(w, 500, "db error")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
