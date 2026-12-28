package store

import "time"

type TrackInput struct {
	VideoID string `json:"videoId"`
	Title   string `json:"title"`
	Artist  string `json:"artist"`
}

func (s *Store) OwnsPlaylist(playlistID, userID int64) bool {
	var one int
	return s.DB.QueryRow(`SELECT 1 FROM playlists WHERE id=? AND user_id=?`, playlistID, userID).Scan(&one) == nil
}

func (s *Store) ListPlaylists(userID int64) ([]map[string]any, error) {
	rows, err := s.DB.Query(`SELECT p.id, p.name, (SELECT COUNT(*) FROM playlist_tracks WHERE playlist_id=p.id)
		FROM playlists p WHERE user_id=? ORDER BY p.created_at DESC`, userID)
	if err != nil {
		return nil, err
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
	return out, nil
}

func (s *Store) CreatePlaylist(userID int64, name string, tracks []TrackInput, validVideoID func(string) bool) (int64, int, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO playlists(user_id,name,created_at) VALUES(?,?,?)`, userID, name, time.Now().Unix())
	if err != nil {
		return 0, 0, err
	}
	id, _ := res.LastInsertId()
	pos := 0
	for _, t := range tracks {
		if !validVideoID(t.VideoID) {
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
		return 0, 0, err
	}
	return id, pos, nil
}

func (s *Store) GetPlaylist(playlistID int64) (string, []map[string]string, error) {
	var name string
	if err := s.DB.QueryRow(`SELECT name FROM playlists WHERE id=?`, playlistID).Scan(&name); err != nil {
		return "", nil, err
	}
	rows, err := s.DB.Query(`SELECT video_id, title, artist FROM playlist_tracks WHERE playlist_id=? ORDER BY position`, playlistID)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	tracks := []map[string]string{}
	for rows.Next() {
		var v, t, a string
		rows.Scan(&v, &t, &a)
		tracks = append(tracks, map[string]string{"videoId": v, "title": t, "artist": a})
	}
	return name, tracks, nil
}

func (s *Store) DeletePlaylist(playlistID int64) error {
	_, err := s.DB.Exec(`DELETE FROM playlists WHERE id=?`, playlistID)
	return err
}

func (s *Store) AddTrackToPlaylist(playlistID int64, t TrackInput) error {
	_, err := s.DB.Exec(`INSERT OR IGNORE INTO playlist_tracks(playlist_id, position, video_id, title, artist)
		VALUES(?, (SELECT COALESCE(MAX(position),-1)+1 FROM playlist_tracks WHERE playlist_id=?), ?, ?, ?)`,
		playlistID, playlistID, t.VideoID, t.Title, t.Artist)
	return err
}

func (s *Store) RemoveTrackFromPlaylist(playlistID int64, videoID string) error {
	_, err := s.DB.Exec(`DELETE FROM playlist_tracks WHERE playlist_id=? AND video_id=?`, playlistID, videoID)
	return err
}

func (s *Store) SetPlaylistOrder(playlistID int64, videoIDs []string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, v := range videoIDs {
		if _, err := tx.Exec(`UPDATE playlist_tracks SET position=? WHERE playlist_id=? AND video_id=?`, i, playlistID, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) AddHistory(userID int64, t TrackInput) error {
	_, err := s.DB.Exec(`INSERT INTO history(user_id, video_id, title, artist, played_at) VALUES(?,?,?,?,?)`,
		userID, t.VideoID, t.Title, t.Artist, time.Now().Unix())
	return err
}

func (s *Store) GetHistory(userID int64, limit int) ([]map[string]any, error) {
	rows, err := s.DB.Query(`SELECT video_id, title, artist, played_at FROM history
		WHERE user_id=? ORDER BY played_at DESC, id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var v, t, a string
		var at int64
		rows.Scan(&v, &t, &a, &at)
		out = append(out, map[string]any{"videoId": v, "title": t, "artist": a, "playedAt": at})
	}
	return out, nil
}

func (s *Store) GetPreferences(userID int64) (map[string]string, error) {
	rows, err := s.DB.Query(`SELECT key, value FROM preferences WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		rows.Scan(&k, &v)
		out[k] = v
	}
	return out, nil
}

func (s *Store) PutPreferences(userID int64, prefs map[string]string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range prefs {
		if _, err := tx.Exec(`INSERT INTO preferences(user_id,key,value) VALUES(?,?,?)
			ON CONFLICT(user_id,key) DO UPDATE SET value=excluded.value`, userID, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}
