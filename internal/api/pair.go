package api

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"auralisserver/internal/ytm"
)

type pairing struct {
	username, secret, cookie, regKey string
	reauthUser                       int64
	created                          time.Time
}

type pairFail struct {
	count int
	since time.Time
}

func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func (s *Server) pairCleanup() { // caller holds pairMu
	for c, p := range s.pairs {
		if time.Since(p.created) > 10*time.Minute {
			delete(s.pairs, c)
		}
	}
	for ip, f := range s.pairFails {
		if time.Since(f.since) > 10*time.Minute {
			delete(s.pairFails, ip)
		}
	}
}

func (s *Server) handlePairStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
	}
	if r.ContentLength != 0 {
		if !readJSON(w, r, &in) {
			return
		}
	}
	in.Username = strings.TrimSpace(in.Username)
	regKey := r.Header.Get("X-Registration-Key")
	var reauth int64
	if u, ok := s.tokenUser(r); ok {
		reauth, in.Username = u.ID, u.Name
	} else if in.Username != "" && !usernameRe.MatchString(in.Username) {
		jsonErr(w, 400, "username must be 2-32 chars: letters, digits, _ . -")
		return
	}
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	s.pairCleanup()
	if len(s.pairs) >= 20 {
		jsonErr(w, 429, "too many pairing requests, try again later")
		return
	}
	var code string
	for {
		n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
		code = fmt.Sprintf("%06d", n.Int64())
		if _, taken := s.pairs[code]; !taken {
			break
		}
	}
	secret := randHex(16)
	s.pairs[code] = &pairing{username: in.Username, secret: secret, regKey: regKey, reauthUser: reauth, created: time.Now()}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	writeJSON(w, 200, map[string]any{"code": code, "secret": secret, "url": scheme + "://" + r.Host + "/pair", "expiresIn": 600})
}

func (s *Server) handlePairSubmit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code   string `json:"code"`
		Cookie string `json:"cookie"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	code := strings.Map(func(c rune) rune {
		if c >= '0' && c <= '9' {
			return c
		}
		return -1
	}, in.Code)
	cookie := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in.Cookie), "Cookie:"))
	ip := clientIP(r)
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	s.pairCleanup()
	if f := s.pairFails[ip]; f != nil && f.count >= 10 {
		jsonErr(w, 429, "too many wrong codes, wait a few minutes")
		return
	}
	p, ok := s.pairs[code]
	if !ok {
		f := s.pairFails[ip]
		if f == nil {
			f = &pairFail{since: time.Now()}
			s.pairFails[ip] = f
		}
		f.count++
		jsonErr(w, 404, "unknown or expired code")
		return
	}
	if p.cookie != "" {
		jsonErr(w, 409, "code already used")
		return
	}
	if !ytm.ValidCookie(cookie) {
		jsonErr(w, 400, "that doesn't look like the Cookie header (no SAPISID found)")
		return
	}
	p.cookie = cookie
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handlePairStatus(w http.ResponseWriter, r *http.Request) {
	code, secret := r.URL.Query().Get("code"), r.URL.Query().Get("secret")
	s.pairMu.Lock()
	s.pairCleanup()
	p, ok := s.pairs[code]
	if !ok || subtle.ConstantTimeCompare([]byte(secret), []byte(p.secret)) != 1 {
		s.pairMu.Unlock()
		jsonErr(w, 404, "unknown or expired code")
		return
	}
	if p.cookie == "" {
		s.pairMu.Unlock()
		writeJSON(w, 200, map[string]string{"status": "pending"})
		return
	}
	delete(s.pairs, code)
	s.pairMu.Unlock()

	if p.reauthUser != 0 {
		if err := s.store.UpdateUserCookie(p.reauthUser, p.cookie); err != nil {
			jsonErr(w, 500, "db error")
			return
		}
		writeJSON(w, 200, map[string]string{"status": "done"})
		return
	}
	token, name, _, codeHTTP, errMsg := s.authenticateWithGoogle(r.Context(), p.cookie, p.username, p.regKey)
	if errMsg != "" {
		jsonErr(w, codeHTTP, errMsg)
		return
	}
	slog.Info("user authenticated via pairing", "user", name)
	writeJSON(w, 200, map[string]string{"status": "done", "token": token, "username": name})
}

func (s *Server) handlePairPage(w http.ResponseWriter, r *http.Request) {
	pagePath := filepath.Join(s.cfg.WebDir, "pair.html")
	if _, err := os.Stat(pagePath); err != nil {
		slog.Error("pair page not found", "path", pagePath, "err", err)
		http.Error(w, "pairing page not found (check WEB_DIR)", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, pagePath)
}
