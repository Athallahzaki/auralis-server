package api

import (
	"context"
	"net/http"

	"auralisserver/internal/ytm"
)

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ytm.VideoIDRe.MatchString(id) {
		jsonErr(w, 400, "invalid video id")
		return
	}
	if r.URL.Query().Get("live") == "1" {
		s.media.ServeLive(w, r, id, jsonErr)
		return
	}
	s.media.ServeFile(w, r, id, false, jsonErr)
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ytm.VideoIDRe.MatchString(id) {
		jsonErr(w, 400, "invalid video id")
		return
	}
	s.media.ServeFile(w, r, id, true, jsonErr)
}

func (s *Server) handlePrepare(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ytm.VideoIDRe.MatchString(id) {
		jsonErr(w, 400, "invalid video id")
		return
	}
	go s.media.EnsureFile(context.Background(), id)
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handlePlayed(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ytm.VideoIDRe.MatchString(id) {
		jsonErr(w, 400, "invalid video id")
		return
	}
	if err := s.media.RecordPlay(id); err != nil {
		jsonErr(w, 500, "db error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
