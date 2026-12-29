package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"auralisserver/internal/config"
	"auralisserver/internal/media"
	"auralisserver/internal/store"
	"auralisserver/internal/ytm"
)

type ctxKey struct{}

var (
	usernameRe    = regexp.MustCompile(`^[A-Za-z0-9_.-]{2,32}$`)
	localeTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{2,10}$`)
)

type Server struct {
	cfg   config.Config
	store *store.Store
	ytm   *ytm.Client
	media *media.Manager

	pairs     map[string]*pairing
	pairMu    sync.Mutex
	pairFails map[string]*pairFail
}

func New(cfg config.Config, st *store.Store, yt *ytm.Client, med *media.Manager) *Server {
	return &Server{
		cfg:       cfg,
		store:     st,
		ytm:       yt,
		media:     med,
		pairs:     map[string]*pairing{},
		pairFails: map[string]*pairFail{},
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	mux.HandleFunc("POST /api/v1/auth/google", s.handleGoogleAuth)
	mux.HandleFunc("POST /api/v1/auth/logout", s.auth(s.handleLogout))
	mux.HandleFunc("PUT /api/v1/auth/cookie", s.auth(s.handleUpdateCookie))
	mux.HandleFunc("GET /api/v1/auth/me", s.auth(s.handleMe))
	mux.HandleFunc("PUT /api/v1/auth/username", s.auth(s.handleUpdateUsername))

	mux.HandleFunc("GET /api/v1/home", s.auth(s.ytmHandler(s.handleHome)))
	mux.HandleFunc("GET /api/v1/search", s.auth(s.ytmHandler(s.handleSearch)))
	mux.HandleFunc("GET /api/v1/search/suggestions", s.auth(s.handleSearchSuggestions))
	mux.HandleFunc("GET /api/v1/library/playlists", s.auth(s.ytmHandler(s.handleLibrary)))
	mux.HandleFunc("GET /api/v1/ytplaylist/{id}", s.auth(s.handleYTPlaylistHTTP))
	mux.HandleFunc("GET /api/v1/queue", s.auth(s.handleQueueHTTP))
	mux.HandleFunc("POST /api/v1/ytplaylists", s.auth(s.handleCreateYT))

	mux.HandleFunc("GET /api/v1/stream/{id}", s.auth(s.handleStream))
	mux.HandleFunc("GET /api/v1/download/{id}", s.auth(s.handleDownload))
	mux.HandleFunc("POST /api/v1/prepare/{id}", s.auth(s.handlePrepare))
	mux.HandleFunc("POST /api/v1/played/{id}", s.auth(s.handlePlayed))

	mux.HandleFunc("GET /pair", s.handlePairPage)
	mux.HandleFunc("POST /pair/submit", s.handlePairSubmit)
	mux.HandleFunc("POST /api/v1/pair/start", s.handlePairStart)
	mux.HandleFunc("GET /api/v1/pair/status", s.handlePairStatus)

	mux.HandleFunc("GET /api/v1/playlists", s.auth(s.listPlaylists))
	mux.HandleFunc("POST /api/v1/playlists", s.auth(s.createPlaylist))
	mux.HandleFunc("GET /api/v1/playlists/{id}", s.auth(s.getPlaylist))
	mux.HandleFunc("DELETE /api/v1/playlists/{id}", s.auth(s.deletePlaylist))
	mux.HandleFunc("POST /api/v1/playlists/{id}/tracks", s.auth(s.addTrack))
	mux.HandleFunc("DELETE /api/v1/playlists/{id}/tracks/{videoId}", s.auth(s.removeTrack))
	mux.HandleFunc("PUT /api/v1/playlists/{id}/order", s.auth(s.setOrder))

	mux.HandleFunc("POST /api/v1/history", s.auth(s.addHistory))
	mux.HandleFunc("GET /api/v1/history", s.auth(s.getHistory))
	mux.HandleFunc("GET /api/v1/preferences", s.auth(s.getPrefs))
	mux.HandleFunc("PUT /api/v1/preferences", s.auth(s.putPrefs))

	return mux
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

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

func userFrom(r *http.Request) store.User {
	u, _ := r.Context().Value(ctxKey{}).(store.User)
	return u
}

func modeOf(r *http.Request) ytm.Mode {
	return ytm.ParseMode(r.URL.Query().Get("mode"))
}

func (s *Server) tokenUser(r *http.Request) (store.User, bool) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" {
		return store.User{}, false
	}
	return s.store.LookupTokenUser(hashToken(tok))
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if tok == "" {
			jsonErr(w, 401, "missing bearer token")
			return
		}
		u, ok := s.store.LookupTokenUser(hashToken(tok))
		if !ok {
			jsonErr(w, 401, "invalid token")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	}
}
