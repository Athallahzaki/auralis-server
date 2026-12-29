package ytm

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	ytmUA        = "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0"
	songsFilter  = "EgWKAQIIAWoMEA4QChADEAQQCRAF"
	videosFilter = "EgIQAQ=="
	// Public key embedded in YouTube's own web client (not a secret).
	ytWebKey = "AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8"
)

type Client struct {
	http      *http.Client
	defaultHL string
	defaultGL string
	pageID    string

	visMu   sync.RWMutex
	visitor map[string]string
}

func New(hl, gl, pageID string) *Client {
	if hl == "" {
		hl = "en"
	}
	if gl == "" {
		gl = "US"
	}
	return &Client{
		http:      &http.Client{Timeout: 20 * time.Second},
		defaultHL: hl,
		defaultGL: gl,
		pageID:    pageID,
		visitor:   map[string]string{},
	}
}

func cookieValue(cookie, name string) string {
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, name+"=") {
			return strings.TrimPrefix(part, name+"=")
		}
	}
	return ""
}

func sapisid(cookie string) string {
	if v := cookieValue(cookie, "__Secure-3PAPISID"); v != "" {
		return v
	}
	return cookieValue(cookie, "SAPISID")
}

func ValidCookie(c string) bool {
	return !strings.ContainsAny(c, "\r\n") && sapisid(c) != ""
}

func sapisidHash(scheme string, ts int64, sid, origin string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%d %s %s", ts, sid, origin)))
	return fmt.Sprintf("%s %d_%x", scheme, ts, sum)
}

func authHeader(cookie, origin string) (string, error) {
	sid := sapisid(cookie)
	if sid == "" {
		return "", fmt.Errorf("cookie has no SAPISID / __Secure-3PAPISID")
	}
	ts := time.Now().Unix()
	parts := []string{sapisidHash("SAPISIDHASH", ts, sid, origin)}
	if p1 := cookieValue(cookie, "__Secure-1PAPISID"); p1 != "" {
		parts = append(parts, sapisidHash("SAPISID1PHASH", ts, p1, origin))
	}
	if p3 := cookieValue(cookie, "__Secure-3PAPISID"); p3 != "" {
		parts = append(parts, sapisidHash("SAPISID3PHASH", ts, p3, origin))
	}
	return strings.Join(parts, " "), nil
}

func (y *Client) visitorKey(mode Mode, cookie string) string {
	sum := sha256.Sum256([]byte(string(mode) + ":" + sapisid(cookie)))
	return hex.EncodeToString(sum[:8])
}

func (y *Client) getVisitor(key string) string {
	y.visMu.RLock()
	defer y.visMu.RUnlock()
	return y.visitor[key]
}

func (y *Client) setVisitor(key, v string) {
	if v == "" {
		return
	}
	y.visMu.Lock()
	defer y.visMu.Unlock()
	if len(y.visitor) > 512 {
		y.visitor = map[string]string{}
	}
	y.visitor[key] = v
}

func (y *Client) call(ctx context.Context, mode Mode, cookie, endpoint string, extra map[string]any) (map[string]any, error) {
	st := mode.site()
	hl, gl := y.defaultHL, y.defaultGL
	if loc, ok := ctx.Value(localeCtxKey{}).(ytLocale); ok {
		if loc.hl != "" {
			hl = loc.hl
		}
		if loc.gl != "" {
			gl = loc.gl
		}
	}
	vKey := y.visitorKey(mode, cookie)
	vis := y.getVisitor(vKey)
	clientCtx := map[string]any{
		"clientName": st.client, "clientVersion": st.version, "hl": hl, "gl": gl,
	}
	if vis != "" {
		clientCtx["visitorData"] = vis
	}
	body := map[string]any{
		"context": map[string]any{"client": clientCtx},
	}
	for k, v := range extra {
		body[k] = v
	}
	buf, _ := json.Marshal(body)
	auth, err := authHeader(cookie, st.origin)
	if err != nil {
		return nil, err
	}
	url := st.origin + "/youtubei/v1/" + endpoint + "?prettyPrint=false"
	if mode == ModeYouTube {
		url += "&key=" + ytWebKey
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ytmUA)
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Authorization", auth)
	req.Header.Set("Origin", st.origin)
	req.Header.Set("X-Origin", st.origin)
	req.Header.Set("X-Goog-AuthUser", "0")
	req.Header.Set("X-YouTube-Client-Name", st.clientID)
	req.Header.Set("X-YouTube-Client-Version", st.version)
	if vis != "" {
		req.Header.Set("X-Goog-Visitor-Id", vis)
	}
	if y.pageID != "" {
		req.Header.Set("X-Goog-PageId", y.pageID)
	}
	resp, err := y.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, fmt.Errorf("youtube returned %d: %s", resp.StatusCode, snippet)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if vd := str(dig(out, "responseContext", "visitorData")); vd != "" {
		y.setVisitor(vKey, vd)
	}
	return out, nil
}

func (y *Client) parse(mode Mode, res map[string]any, videoTitle string, mixesFirst bool) []Section {
	if mode == ModeYouTube {
		var c ytCollected
		walkYT(res, &c)
		return c.sections(videoTitle, mixesFirst)
	}
	var out []Section
	collectSections(res, &out)
	return out
}

func (y *Client) browse(ctx context.Context, mode Mode, cookie, browseID, videoTitle string, mixesFirst bool) ([]Section, error) {
	res, err := y.call(ctx, mode, cookie, "browse", map[string]any{"browseId": browseID})
	if err != nil {
		return nil, err
	}
	return y.parse(mode, res, videoTitle, mixesFirst), nil
}

func (y *Client) Home(ctx context.Context, mode Mode, cookie string) ([]Section, error) {
	if mode == ModeYouTube {
		var (
			wg       sync.WaitGroup
			mainSecs []Section
			mainErr  error
			podItems []Item
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			mainSecs, mainErr = y.browse(ctx, mode, cookie, "FEwhat_to_watch", "Recommended", true)
		}()
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			if secs, err := y.browse(pctx, mode, cookie, "FEpodcasts", "Podcasts", false); err == nil {
				for _, sec := range secs {
					podItems = append(podItems, sec.Items...)
				}
				podItems = dedupe(podItems)
				if len(podItems) > 20 {
					podItems = podItems[:20]
				}
			}
		}()
		wg.Wait()
		if mainErr != nil {
			return nil, mainErr
		}
		if len(podItems) > 0 {
			hasPod := false
			for i := range mainSecs {
				if mainSecs[i].Title == "Podcasts" {
					mainSecs[i].Items = dedupe(append(mainSecs[i].Items, podItems...))
					hasPod = true
					break
				}
			}
			if !hasPod {
				mainSecs = append(mainSecs, Section{Title: "Podcasts", Items: podItems})
			}
		}
		return mainSecs, nil
	}
	return y.browse(ctx, mode, cookie, "FEmusic_home", "", false)
}

// SearchSuggestions returns live autocomplete query suggestions from YouTube.
func (y *Client) SearchSuggestions(ctx context.Context, mode Mode, q string) ([]string, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []string{}, nil
	}
	hl, gl := y.defaultHL, y.defaultGL
	if loc, ok := ctx.Value(localeCtxKey{}).(ytLocale); ok {
		if loc.hl != "" {
			hl = loc.hl
		}
		if loc.gl != "" {
			gl = loc.gl
		}
	}
	ds := "yt"
	if mode == ModeMusic {
		ds = "yt"
	}
	u := fmt.Sprintf("https://suggestqueries-clients6.youtube.com/complete/search?client=firefox&ds=%s&hl=%s&gl=%s&q=%s",
		ds, url.QueryEscape(hl), url.QueryEscape(gl), url.QueryEscape(q))
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("User-Agent", ytmUA)
	resp, err := y.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return []string{}, nil
	}
	var raw []any
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil || len(raw) < 2 {
		return []string{}, nil
	}
	arr, _ := raw[1].([]any)
	out := make([]string, 0, len(arr))
	for _, el := range arr {
		if s, ok := el.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
			if len(out) >= 10 {
				break
			}
		}
	}
	return out, nil
}

func (y *Client) LibraryPlaylists(ctx context.Context, mode Mode, cookie string) ([]Section, error) {
	if mode == ModeYouTube {
		return y.browse(ctx, mode, cookie, "FEplaylist_aggregation", "Videos", false)
	}
	return y.browse(ctx, mode, cookie, "FEmusic_liked_playlists", "", false)
}

// Playlist opens a playlist/album/channel. Mixes (RD...) are "radio" playlists
// and only exist through the `next` endpoint, so they are routed to Queue.
func (y *Client) Playlist(ctx context.Context, mode Mode, cookie, id, seedVideoID string) (QueueResult, error) {
	if isRadioID(id) {
		pl := strings.TrimPrefix(id, "VL")
		if seedVideoID == "" {
			seedVideoID = inferSeedVideoID(pl)
		}
		return y.Queue(ctx, mode, cookie, seedVideoID, pl, "")
	}
	if !strings.HasPrefix(id, "VL") && !strings.HasPrefix(id, "MPRE") && !strings.HasPrefix(id, "UC") {
		id = "VL" + id
	}
	secs, err := y.browse(ctx, mode, cookie, id, "Tracks", false)
	return QueueResult{Sections: secs}, err
}

func (y *Client) Search(ctx context.Context, mode Mode, cookie, q string, onlyPrimary bool) ([]Section, error) {
	extra := map[string]any{"query": q}
	if onlyPrimary {
		if mode == ModeYouTube {
			extra["params"] = videosFilter
		} else {
			extra["params"] = songsFilter
		}
	}
	res, err := y.call(ctx, mode, cookie, "search", extra)
	if err != nil {
		return nil, err
	}
	return y.parse(mode, res, "Videos", false), nil
}

// Queue returns the "up next" list (plus optional continuation token) for a
// video (auto-mix/radio), playlist/mix id, or continuation token.
func (y *Client) Queue(ctx context.Context, mode Mode, cookie, videoID, playlistID, continuation string) (QueueResult, error) {
	extra := map[string]any{}
	if continuation != "" {
		extra["continuation"] = continuation
	} else {
		if videoID != "" {
			extra["videoId"] = videoID
		}
		switch {
		case playlistID != "":
			extra["playlistId"] = playlistID
		case mode == ModeYouTube:
			extra["playlistId"] = "RD" + videoID
		default:
			extra["playlistId"] = "RDAMVM" + videoID
			extra["params"] = "wAEB"
		}
	}
	if mode == ModeMusic {
		extra["enablePersistentPlaylistPanel"] = true
		extra["isAudioOnly"] = true
		extra["tunerSettingValue"] = "AUTOMIX_SETTING_NORMAL"
	}
	res, err := y.call(ctx, mode, cookie, "next", extra)
	if err != nil {
		return QueueResult{}, err
	}
	var items []Item
	collectPanel(res, &items)
	items = dedupe(items)
	cont := findContinuation(res)
	if len(items) == 0 {
		return QueueResult{Continuation: cont}, nil
	}
	return QueueResult{Sections: []Section{{Title: "Up next", Items: items}}, Continuation: cont}, nil
}

// Account queries InnerTube account_menu to verify the cookie and derive a
// stable identifier for the signed-in Google/YouTube account.
func (y *Client) Account(ctx context.Context, cookie string) (*AccountInfo, error) {
	res, err := y.call(ctx, ModeMusic, cookie, "account/account_menu", map[string]any{"deviceTheme": "DEVICE_THEME_SUPPORTED"})
	if err != nil {
		res, err = y.call(ctx, ModeYouTube, cookie, "account/account_menu", map[string]any{"deviceTheme": "DEVICE_THEME_SUPPORTED"})
		if err != nil {
			return nil, err
		}
	}
	info := parseAccountInfo(res)
	if info == nil || info.GoogleID == "" {
		return nil, fmt.Errorf("cookie is not signed into a Google/YouTube account")
	}
	return info, nil
}

// CreatePlaylist creates a real playlist on the user's YouTube account.
func (y *Client) CreatePlaylist(ctx context.Context, mode Mode, cookie, title, privacy string, ids []string) (string, error) {
	body := map[string]any{"title": title, "description": "", "privacyStatus": privacy}
	if len(ids) > 0 {
		body["videoIds"] = ids
	}
	res, err := y.call(ctx, mode, cookie, "playlist/create", body)
	if err != nil {
		return "", err
	}
	id := str(res["playlistId"])
	if id == "" {
		return "", fmt.Errorf("youtube did not return a playlist id")
	}
	return id, nil
}
