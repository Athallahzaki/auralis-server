package store

import "time"

type User struct {
	ID     int64
	Name   string
	Cookie string
}

func (s *Store) LookupTokenUser(tokenHash string) (User, bool) {
	if tokenHash == "" {
		return User{}, false
	}
	var u User
	err := s.DB.QueryRow(`SELECT u.id, u.username, u.yt_cookie FROM sessions s
		JOIN users u ON u.id = s.user_id WHERE s.token_hash=?`, tokenHash).Scan(&u.ID, &u.Name, &u.Cookie)
	if err == nil {
		return u, true
	}
	// Backwards compatibility with legacy single-token users table rows.
	err = s.DB.QueryRow(`SELECT id, username, yt_cookie FROM users WHERE token_hash=?`, tokenHash).
		Scan(&u.ID, &u.Name, &u.Cookie)
	return u, err == nil
}

func (s *Store) FindUserByGoogleID(googleID string) (int64, string, bool) {
	var uid int64
	var name string
	err := s.DB.QueryRow(`SELECT id, username FROM users WHERE google_id=?`, googleID).Scan(&uid, &name)
	return uid, name, err == nil
}

func (s *Store) FindLegacyUserByUsername(username string) (int64, string, bool) {
	var uid int64
	var gid string
	err := s.DB.QueryRow(`SELECT id, COALESCE(google_id, '') FROM users WHERE username=?`, username).Scan(&uid, &gid)
	return uid, gid, err == nil
}

func (s *Store) UsernameExists(username string) bool {
	var one int
	return s.DB.QueryRow(`SELECT 1 FROM users WHERE username=?`, username).Scan(&one) == nil
}

func (s *Store) UpdateUserCookie(userID int64, cookie string) error {
	_, err := s.DB.Exec(`UPDATE users SET yt_cookie=? WHERE id=?`, cookie, userID)
	return err
}

func (s *Store) LinkGoogleAccount(userID int64, googleID, cookie string) error {
	_, err := s.DB.Exec(`UPDATE users SET google_id=?, yt_cookie=? WHERE id=?`, googleID, cookie, userID)
	return err
}

func (s *Store) CreateUserWithSession(username, tokenHash, cookie, googleID string) (int64, error) {
	now := time.Now().Unix()
	res, err := s.DB.Exec(`INSERT INTO users(username, token_hash, yt_cookie, created_at, google_id) VALUES(?,?,?,?,?)`,
		username, tokenHash, cookie, now, googleID)
	if err != nil {
		return 0, err
	}
	uid, _ := res.LastInsertId()
	_, _ = s.DB.Exec(`INSERT OR IGNORE INTO sessions(token_hash, user_id, created_at) VALUES(?,?,?)`, tokenHash, uid, now)
	return uid, nil
}

func (s *Store) CreateSession(userID int64, tokenHash string) error {
	_, err := s.DB.Exec(`INSERT INTO sessions(token_hash, user_id, created_at) VALUES(?,?,?)`,
		tokenHash, userID, time.Now().Unix())
	return err
}

func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.DB.Exec(`DELETE FROM sessions WHERE token_hash=?`, tokenHash)
	return err
}
