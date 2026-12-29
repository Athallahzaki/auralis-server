package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"

	"auralisserver/internal/ytm"
)

func (s *Server) issueSession(userID int64) (string, error) {
	b := make([]byte, 32)
	rand.Read(b)
	token := "ytm_" + hex.EncodeToString(b)
	return token, s.store.CreateSession(userID, hashToken(token))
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
	if !ytm.ValidCookie(cookie) {
		return "", "", false, 400, "cookie must be the full Cookie header from music.youtube.com (needs SAPISID)"
	}
	acc, err := s.ytm.Account(ctx, cookie)
	if err != nil {
		slog.Warn("google account verification failed", "err", err)
		return "", "", false, 401, "could not verify Google account (cookie may be expired or signed out)"
	}

	// 1. Existing user matched by verified Google account ID.
	if uid, existingName, ok := s.store.FindUserByGoogleID(acc.GoogleID); ok {
		if err := s.store.UpdateUserCookie(uid, cookie); err != nil {
			return "", "", false, 500, "db error"
		}
		_ = s.store.UpdateUserProfile(uid, acc.DisplayName, acc.Email, acc.AvatarURL)
		if false {
			return "", "", false, 500, "db error"
		}
		tok, err := s.issueSession(uid)
		if err != nil {
			return "", "", false, 500, "db error"
		}
		slog.Info("user signed in via Google account", "user", existingName)
		return tok, existingName, false, 200, ""
	}

	// 2. Legacy upgrade: link existing user without google_id if regKey matches.
	if requestedUsername != "" && s.validRegKey(regKey) {
		if legacyID, legacyGID, ok := s.store.FindLegacyUserByUsername(requestedUsername); ok && legacyGID == "" {
			if err := s.store.LinkGoogleAccount(legacyID, acc.GoogleID, cookie, acc.DisplayName, acc.Email, acc.AvatarURL); err != nil {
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
		if !s.store.UsernameExists(name) {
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
	if _, err := s.store.CreateUserWithSession(name, hashToken(tok), cookie, acc.GoogleID, acc.DisplayName, acc.Email, acc.AvatarURL); err != nil {
		return "", "", false, 500, "db error"
	}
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
		_ = s.store.DeleteSession(hashToken(tok))
	}
	w.WriteHeader(204)
}

func (s *Server) handleUpdateCookie(w http.ResponseWriter, r *http.Request) {
	var in struct{ Cookie string }
	if !readJSON(w, r, &in) {
		return
	}
	if !ytm.ValidCookie(in.Cookie) {
		jsonErr(w, 400, "invalid cookie")
		return
	}
	if err := s.store.UpdateUserCookie(userFrom(r).ID, in.Cookie); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}


func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	if u.DisplayName == "" && u.AvatarURL == "" && u.Email == "" && u.Cookie != "" {
		if acc, err := s.ytm.Account(r.Context(), u.Cookie); err == nil && acc != nil {
			u.DisplayName = acc.DisplayName
			u.Email = acc.Email
			u.AvatarURL = acc.AvatarURL
			_ = s.store.UpdateUserProfile(u.ID, u.DisplayName, u.Email, u.AvatarURL)
		}
	}
	writeJSON(w, 200, map[string]string{
		"username":    u.Name,
		"displayName": u.DisplayName,
		"email":       u.Email,
		"avatarUrl":   u.AvatarURL,
	})
}

func (s *Server) handleUpdateUsername(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Username)
	if !usernameRe.MatchString(name) {
		jsonErr(w, 400, "username must be 2-32 chars: letters, digits, _ . -")
		return
	}
	u := userFrom(r)
	if s.store.UsernameTakenByOther(name, u.ID) {
		jsonErr(w, 409, "username already taken")
		return
	}
	if err := s.store.UpdateUsername(u.ID, name); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, map[string]string{"username": name})
}
