package ytm

import (
	"context"
	"regexp"
)

// Mode selects which InnerTube client/site is used. Both share one backend and
// one set of cookies; they differ only in client identity and response layout.
type Mode string

const (
	ModeMusic   Mode = "music"
	ModeYouTube Mode = "youtube"
)

var (
	VideoIDRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	BrowseIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{2,80}$`)
)

func ParseMode(s string) Mode {
	if s == string(ModeYouTube) {
		return ModeYouTube
	}
	return ModeMusic
}

type site struct{ origin, client, version, clientID string }

func (m Mode) site() site {
	if m == ModeYouTube {
		return site{"https://www.youtube.com", "WEB", "2.20260101.00.00", "1"}
	}
	return site{"https://music.youtube.com", "WEB_REMIX", "1.20260101.01.00", "67"}
}

type ytLocale struct{ hl, gl string }
type localeCtxKey struct{}

func WithLocale(ctx context.Context, hl, gl string) context.Context {
	return context.WithValue(ctx, localeCtxKey{}, ytLocale{hl: hl, gl: gl})
}

type Item struct {
	Type        string `json:"type"` // song | album | artist | playlist | mix
	ID          string `json:"id"`
	SeedVideoID string `json:"seedVideoId,omitempty"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle,omitempty"`
	Thumb       string `json:"thumbnail,omitempty"`
	Duration    int    `json:"duration,omitempty"` // seconds, 0 = unknown
}

type Section struct {
	Title string `json:"title"`
	Items []Item `json:"items"`
}

type QueueResult struct {
	Sections     []Section `json:"sections"`
	Continuation string    `json:"continuation,omitempty"`
}

type AccountInfo struct {
	GoogleID    string
	DisplayName string
	Handle      string
	Email       string
	AvatarURL   string
}
