package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"auralisserver/internal/store"
	"auralisserver/internal/ytm"
)

type badRequestError string

func (e badRequestError) Error() string { return string(e) }

func (s *Server) ytmHandler(f func(r *http.Request, u store.User) ([]ytm.Section, error)) http.HandlerFunc {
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
	return ytm.WithLocale(r.Context(), hl, strings.ToUpper(gl))
}

func (s *Server) handleHome(r *http.Request, u store.User) ([]ytm.Section, error) {
	return s.ytm.Home(ytCtx(r), modeOf(r), u.Cookie)
}

func (s *Server) handleSearch(r *http.Request, u store.User) ([]ytm.Section, error) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return nil, nil
	}
	f := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("filter")))
	onlyPrimary := f == "songs" || f == "videos" || f == "only" || f == "1" || f == "true"
	return s.ytm.Search(ytCtx(r), modeOf(r), u.Cookie, q, onlyPrimary)
}

func (s *Server) handleLibrary(r *http.Request, u store.User) ([]ytm.Section, error) {
	return s.ytm.LibraryPlaylists(ytCtx(r), modeOf(r), u.Cookie)
}

func (s *Server) handleYTPlaylistHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ytm.BrowseIDRe.MatchString(id) {
		jsonErr(w, 400, "invalid playlist id")
		return
	}
	seed := strings.TrimSpace(r.URL.Query().Get("videoId"))
	if seed != "" && !ytm.VideoIDRe.MatchString(seed) {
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

func (s *Server) handleQueueHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	vid, pl, cont := q.Get("videoId"), q.Get("playlistId"), strings.TrimSpace(q.Get("continuation"))
	if cont == "" && ((vid == "" && pl == "") || (vid != "" && !ytm.VideoIDRe.MatchString(vid)) || (pl != "" && !ytm.BrowseIDRe.MatchString(pl))) {
		jsonErr(w, 400, "videoId, playlistId, or continuation required")
		return
	}
	res, err := s.ytm.Queue(ytCtx(r), modeOf(r), userFrom(r).Cookie, vid, pl, cont)
	if err != nil {
		slog.Error("youtube queue request failed", "path", r.URL.Path, "err", err)
		jsonErr(w, 502, "youtube music request failed (cookie may have expired)")
		return
	}
	writeJSON(w, 200, res)
}

// POST /api/v1/ytplaylists: creates a real playlist on the user's YouTube account.
func (s *Server) handleCreateYT(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title    string   `json:"title"`
		Privacy  string   `json:"privacy"`
		VideoIDs []string `json:"videoIds"`
		Mode     string   `json:"mode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len(in.Title) > 100 {
		jsonErr(w, 400, "title required (max 100 chars)")
		return
	}
	switch in.Privacy {
	case "PUBLIC", "UNLISTED", "PRIVATE":
	default:
		in.Privacy = "PRIVATE"
	}
	if len(in.VideoIDs) > 200 {
		jsonErr(w, 400, "too many tracks (max 200)")
		return
	}
	for _, v := range in.VideoIDs {
		if !ytm.VideoIDRe.MatchString(v) {
			jsonErr(w, 400, "invalid videoId in list")
			return
		}
	}
	id, err := s.ytm.CreatePlaylist(r.Context(), ytm.ParseMode(in.Mode), userFrom(r).Cookie, in.Title, in.Privacy, in.VideoIDs)
	if err != nil {
		slog.Error("create youtube playlist failed", "err", err)
		jsonErr(w, 502, "could not create the YouTube playlist")
		return
	}
	writeJSON(w, 201, map[string]string{"playlistId": id})
}


func (s *Server) handleSearchSuggestions(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, 200, map[string]any{"suggestions": []string{}})
		return
	}
	items, err := s.ytm.SearchSuggestions(ytCtx(r), modeOf(r), q)
	if err != nil {
		slog.Warn("search suggestions failed", "err", err)
		writeJSON(w, 200, map[string]any{"suggestions": []string{}})
		return
	}
	writeJSON(w, 200, map[string]any{"suggestions": items})
}
