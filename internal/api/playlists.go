package api

import (
	"net/http"
	"strconv"
	"strings"

	"auralisserver/internal/store"
	"auralisserver/internal/ytm"
)

func (s *Server) ownsPlaylist(r *http.Request) (int64, bool) {
	pid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, false
	}
	return pid, s.store.OwnsPlaylist(pid, userFrom(r).ID)
}

func (s *Server) listPlaylists(w http.ResponseWriter, r *http.Request) {
	out, err := s.store.ListPlaylists(userFrom(r).ID)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) createPlaylist(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string             `json:"name"`
		Tracks []store.TrackInput `json:"tracks"`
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
	id, count, err := s.store.CreatePlaylist(userFrom(r).ID, in.Name, in.Tracks, ytm.VideoIDRe.MatchString)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "name": in.Name, "trackCount": count})
}

func (s *Server) getPlaylist(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.ownsPlaylist(r)
	if !ok {
		jsonErr(w, 404, "playlist not found")
		return
	}
	name, tracks, err := s.store.GetPlaylist(pid)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, map[string]any{"id": pid, "name": name, "tracks": tracks})
}

func (s *Server) deletePlaylist(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.ownsPlaylist(r)
	if !ok {
		jsonErr(w, 404, "playlist not found")
		return
	}
	if err := s.store.DeletePlaylist(pid); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	w.WriteHeader(204)
}

func (s *Server) addTrack(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.ownsPlaylist(r)
	if !ok {
		jsonErr(w, 404, "playlist not found")
		return
	}
	var in store.TrackInput
	if !readJSON(w, r, &in) {
		return
	}
	if !ytm.VideoIDRe.MatchString(in.VideoID) {
		jsonErr(w, 400, "invalid videoId")
		return
	}
	if err := s.store.AddTrackToPlaylist(pid, in); err != nil {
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
	if err := s.store.RemoveTrackFromPlaylist(pid, r.PathValue("videoId")); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	w.WriteHeader(204)
}

func (s *Server) setOrder(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.ownsPlaylist(r)
	if !ok {
		jsonErr(w, 404, "playlist not found")
		return
	}
	var in struct {
		VideoIDs []string `json:"videoIds"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.store.SetPlaylistOrder(pid, in.VideoIDs); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) addHistory(w http.ResponseWriter, r *http.Request) {
	var in store.TrackInput
	if !readJSON(w, r, &in) {
		return
	}
	if !ytm.VideoIDRe.MatchString(in.VideoID) {
		jsonErr(w, 400, "invalid videoId")
		return
	}
	if err := s.store.AddHistory(userFrom(r).ID, in); err != nil {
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
	out, err := s.store.GetHistory(userFrom(r).ID, limit)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) getPrefs(w http.ResponseWriter, r *http.Request) {
	out, err := s.store.GetPreferences(userFrom(r).ID)
	if err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) putPrefs(w http.ResponseWriter, r *http.Request) {
	var in map[string]string
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.store.PutPreferences(userFrom(r).ID, in); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
