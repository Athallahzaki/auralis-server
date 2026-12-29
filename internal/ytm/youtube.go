package ytm

import (
	"regexp"
	"strconv"
	"strings"
)

var timeRe = regexp.MustCompile(`^\d{1,2}(:\d{2}){1,2}$`)

// parseDuration turns "3:45" / "1:02:03" into seconds (0 if not a time).
func parseDuration(s string) int {
	s = strings.TrimSpace(s)
	if !timeRe.MatchString(s) {
		return 0
	}
	total := 0
	for _, p := range strings.Split(s, ":") {
		n, _ := strconv.Atoi(p)
		total = total*60 + n
	}
	return total
}

func textOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if s := str(dig(v, "simpleText")); s != "" {
		return s
	}
	return runsText(v)
}

func isRadioID(id string) bool { return strings.HasPrefix(id, "RD") || strings.HasPrefix(id, "VLRD") }

// inferSeedVideoID extracts the 11-char seed video ID from standard "RD<videoId>" mix IDs.
func inferSeedVideoID(playlistID string) string {
	pl := strings.TrimPrefix(playlistID, "VL")
	if strings.HasPrefix(pl, "RD") && len(pl) == 13 && VideoIDRe.MatchString(pl[2:]) {
		return pl[2:]
	}
	return ""
}

func findWatchVideoID(v any) string {
	switch t := v.(type) {
	case map[string]any:
		if we, ok := t["watchEndpoint"].(map[string]any); ok {
			if vid := str(we["videoId"]); VideoIDRe.MatchString(vid) {
				return vid
			}
		}
		for _, k := range sortedKeys(t) {
			if vid := findWatchVideoID(t[k]); vid != "" {
				return vid
			}
		}
	case []any:
		for _, c := range t {
			if vid := findWatchVideoID(c); vid != "" {
				return vid
			}
		}
	}
	return ""
}

func findContinuation(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for _, key := range []string{"nextRadioContinuationData", "nextContinuationData", "automixPreviewVideoRenderer"} {
			if m, ok := t[key].(map[string]any); ok {
				if tok := str(m["continuation"]); tok != "" {
					return tok
				}
			}
		}
		if cc, ok := t["continuationCommand"].(map[string]any); ok {
			if tok := str(cc["token"]); tok != "" {
				return tok
			}
		}
		for _, k := range sortedKeys(t) {
			if tok := findContinuation(t[k]); tok != "" {
				return tok
			}
		}
	case []any:
		for _, c := range t {
			if tok := findContinuation(c); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func parseAccountInfo(res map[string]any) *AccountInfo {
	var name, handle, email, avatar, channelID string
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if hdr, ok := t["activeAccountHeaderRenderer"].(map[string]any); ok {
				if n := strings.TrimSpace(textOf(hdr["accountName"])); n != "" && name == "" {
					name = n
				}
				if h := strings.TrimSpace(textOf(hdr["channelHandle"])); h != "" && handle == "" {
					handle = h
				}
				if e := strings.TrimSpace(textOf(hdr["email"])); e != "" && email == "" {
					email = e
				}
				if a := strings.TrimSpace(findThumb(hdr["accountPhoto"])); a != "" && avatar == "" {
					avatar = a
				}
			}
			if be, ok := t["browseEndpoint"].(map[string]any); ok {
				if bid := str(be["browseId"]); strings.HasPrefix(bid, "UC") && len(bid) >= 16 && channelID == "" {
					channelID = bid
				}
			}
			for _, k := range sortedKeys(t) {
				walk(t[k])
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(res)

	var gid string
	switch {
	case channelID != "":
		gid = "ytc:" + channelID
	case handle != "":
		gid = "yth:" + strings.ToLower(handle)
	case email != "":
		gid = "yte:" + strings.ToLower(email)
	case name != "":
		gid = "ytn:" + strings.ToLower(name)
	default:
		return nil
	}
	return &AccountInfo{GoogleID: gid, DisplayName: name, Handle: handle, Email: email, AvatarURL: avatar}
}

func dedupe(items []Item) []Item {
	seen := map[string]bool{}
	var out []Item
	for _, it := range items {
		if it.ID == "" || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		out = append(out, it)
	}
	return out
}

func responsiveDuration(m map[string]any) int {
	var texts []string
	for _, c := range []any{
		dig(m, "fixedColumns", 0, "musicResponsiveListItemFixedColumnRenderer", "text"),
		dig(m, "flexColumns", 1, "musicResponsiveListItemFlexColumnRenderer", "text"),
	} {
		runs, _ := dig(c, "runs").([]any)
		for _, r := range runs {
			texts = append(texts, str(dig(r, "text")))
		}
	}
	for i := len(texts) - 1; i >= 0; i-- {
		if d := parseDuration(texts[i]); d > 0 {
			return d
		}
	}
	return 0
}

// ---------- queue / mix panels (same renderer in both modes) ----------

func parsePanelItem(m map[string]any) *Item {
	id := str(m["videoId"])
	if id == "" {
		return nil
	}
	by := textOf(m["longBylineText"])
	if by == "" {
		by = textOf(m["shortBylineText"])
	}
	return &Item{Type: "song", ID: id, Title: textOf(m["title"]), Subtitle: by,
		Thumb: findThumb(m["thumbnail"]), Duration: parseDuration(textOf(m["lengthText"]))}
}

func collectPanel(v any, out *[]Item) {
	switch t := v.(type) {
	case map[string]any:
		if w, ok := t["playlistPanelVideoWrapperRenderer"].(map[string]any); ok {
			if r, ok := dig(w, "primaryRenderer", "playlistPanelVideoRenderer").(map[string]any); ok {
				if it := parsePanelItem(r); it != nil {
					*out = append(*out, *it)
				}
			}
			return
		}
		if r, ok := t["playlistPanelVideoRenderer"].(map[string]any); ok {
			if it := parsePanelItem(r); it != nil {
				*out = append(*out, *it)
			}
			return
		}
		for _, k := range sortedKeys(t) {
			collectPanel(t[k], out)
		}
	case []any:
		for _, c := range t {
			collectPanel(c, out)
		}
	}
}

// ---------- regular YouTube result parsing ----------

type ytCollected struct{ videos, mixes, podcasts, playlists, channels []Item }

func isShortsURL(v any) bool {
	url := str(dig(v, "navigationEndpoint", "commandMetadata", "webCommandMetadata", "url"))
	if strings.HasPrefix(url, "/shorts/") {
		return true
	}
	if dig(v, "navigationEndpoint", "reelWatchEndpoint") != nil {
		return true
	}
	return false
}

func isFilteredShelf(r map[string]any) bool {
	title := strings.ToLower(strings.TrimSpace(textOf(r["title"])))
	if title == "" {
		title = strings.ToLower(strings.TrimSpace(textOf(dig(r, "header", "richShelfHeaderRenderer", "title"))))
	}
	for _, kw := range []string{"shorts", "breaking news", "top news", "latest news", "news", "berita"} {
		if title == kw || strings.Contains(title, kw) {
			return true
		}
	}
	icon := strings.ToUpper(str(dig(r, "icon", "iconType")))
	if strings.Contains(icon, "SHORTS") || strings.Contains(icon, "NEWS") {
		return true
	}
	return false
}

func isPodcastMeta(parts []string, title string) bool {
	for _, p := range parts {
		if strings.Contains(strings.ToLower(p), "podcast") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(title), "podcast")
}

func ytVideo(r map[string]any) *Item {
	id := str(r["videoId"])
	if id == "" || r["upcomingEventData"] != nil || isShortsURL(r) {
		return nil
	}
	ch := textOf(r["ownerText"])
	if ch == "" {
		ch = textOf(r["shortBylineText"])
	}
	if ch == "" {
		ch = textOf(r["longBylineText"])
	}
	sub := ch
	if v := textOf(r["shortViewCountText"]); v != "" {
		if sub != "" {
			sub += " • "
		}
		sub += v
	}
	dur := parseDuration(textOf(r["lengthText"]))
	if dur == 0 {
		dur, _ = strconv.Atoi(str(r["lengthSeconds"]))
	}
	if dur == 0 && strings.Contains(textOf(r["viewCountText"]), "watching") {
		return nil // live stream
	}
	return &Item{Type: "song", ID: id, Title: textOf(r["title"]), Subtitle: sub,
		Thumb: findThumb(r["thumbnail"]), Duration: dur}
}

func ytPlaylistItem(r map[string]any) *Item {
	id := str(r["playlistId"])
	if id == "" {
		return nil
	}
	t := "playlist"
	seed := ""
	if isRadioID(id) {
		t = "mix"
		seed = findWatchVideoID(r)
		if seed == "" {
			seed = inferSeedVideoID(id)
		}
	}
	return &Item{Type: t, ID: id, SeedVideoID: seed, Title: textOf(r["title"]), Subtitle: textOf(r["shortBylineText"]), Thumb: findThumb(r)}
}

func ytChannel(r map[string]any) *Item {
	id := str(r["channelId"])
	if id == "" {
		return nil
	}
	return &Item{Type: "artist", ID: id, Title: textOf(r["title"]), Subtitle: textOf(r["subscriberCountText"]), Thumb: findThumb(r)}
}

func findSourceURL(v any) string {
	switch t := v.(type) {
	case map[string]any:
		if s, ok := t["sources"].([]any); ok && len(s) > 0 {
			return str(dig(s[len(s)-1], "url"))
		}
		for _, k := range sortedKeys(t) {
			if u := findSourceURL(t[k]); u != "" {
				return u
			}
		}
	case []any:
		for _, c := range t {
			if u := findSourceURL(c); u != "" {
				return u
			}
		}
	}
	return ""
}

func findDuration(v any) int {
	switch t := v.(type) {
	case string:
		return parseDuration(t)
	case map[string]any:
		for _, k := range sortedKeys(t) {
			if d := findDuration(t[k]); d > 0 {
				return d
			}
		}
	case []any:
		for _, c := range t {
			if d := findDuration(c); d > 0 {
				return d
			}
		}
	}
	return 0
}

func (c *ytCollected) addLockup(r map[string]any) {
	id := str(r["contentId"])
	if id == "" {
		return
	}
	var parts []string
	rows, _ := dig(r, "metadata", "lockupMetadataViewModel", "metadata", "contentMetadataViewModel", "metadataRows").([]any)
	for _, row := range rows {
		ps, _ := dig(row, "metadataParts").([]any)
		for _, p := range ps {
			if s := str(dig(p, "text", "content")); s != "" {
				parts = append(parts, s)
			}
		}
	}
	if len(parts) > 2 {
		parts = parts[:2]
	}
	it := Item{ID: id, Title: str(dig(r, "metadata", "lockupMetadataViewModel", "title", "content")),
		Subtitle: strings.Join(parts, " • "), Thumb: findSourceURL(r["contentImage"]), Duration: findDuration(r["contentImage"])}
	if isShortsURL(r) {
		return
	}
	switch str(r["contentType"]) {
	case "LOCKUP_CONTENT_TYPE_SHORTS":
		return
	case "LOCKUP_CONTENT_TYPE_PODCAST":
		it.Type = "playlist"
		c.podcasts = append(c.podcasts, it)
	case "LOCKUP_CONTENT_TYPE_VIDEO":
		it.Type = "song"
		c.videos = append(c.videos, it)
	case "LOCKUP_CONTENT_TYPE_PLAYLIST":
		it.Type = "playlist"
		if isRadioID(id) {
			it.Type = "mix"
			it.SeedVideoID = findWatchVideoID(r)
			if it.SeedVideoID == "" {
				it.SeedVideoID = inferSeedVideoID(id)
			}
			c.mixes = append(c.mixes, it)
		} else if isPodcastMeta(parts, it.Title) {
			c.podcasts = append(c.podcasts, it)
		} else {
			c.playlists = append(c.playlists, it)
		}
	}
}

func walkYT(v any, c *ytCollected) {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range []string{
			"adSlotRenderer", "promotedSparklesWebRenderer",
			"reelShelfRenderer", "reelItemRenderer", "shortsLockupViewModel",
		} {
			if _, ok := t[k]; ok {
				return
			}
		}
		for _, k := range []string{"richShelfRenderer", "shelfRenderer"} {
			if r, ok := t[k].(map[string]any); ok && isFilteredShelf(r) {
				return
			}
		}
		for _, k := range []string{"videoRenderer", "compactVideoRenderer", "gridVideoRenderer", "playlistVideoRenderer"} {
			if r, ok := t[k].(map[string]any); ok {
				if it := ytVideo(r); it != nil {
					c.videos = append(c.videos, *it)
				}
				return
			}
		}
		if r, ok := t["lockupViewModel"].(map[string]any); ok {
			c.addLockup(r)
			return
		}
		for _, k := range []string{"playlistRenderer", "gridPlaylistRenderer", "compactPlaylistRenderer", "radioRenderer", "compactRadioRenderer", "gridRadioRenderer"} {
			if r, ok := t[k].(map[string]any); ok {
				if it := ytPlaylistItem(r); it != nil {
					if it.Type == "mix" {
						c.mixes = append(c.mixes, *it)
					} else {
						c.playlists = append(c.playlists, *it)
					}
				}
				return
			}
		}
		for _, k := range []string{"channelRenderer", "gridChannelRenderer", "compactChannelRenderer"} {
			if r, ok := t[k].(map[string]any); ok {
				if it := ytChannel(r); it != nil {
					c.channels = append(c.channels, *it)
				}
				return
			}
		}
		for _, k := range sortedKeys(t) {
			walkYT(t[k], c)
		}
	case []any:
		for _, ch := range t {
			walkYT(ch, c)
		}
	}
}

func (c *ytCollected) sections(videoTitle string, mixesFirst bool) []Section {
	var out []Section
	add := func(title string, items []Item) {
		if items = dedupe(items); len(items) > 0 {
			out = append(out, Section{Title: title, Items: items})
		}
	}
	if mixesFirst {
		add("Mixes for you", c.mixes)
	}
	add(videoTitle, c.videos)
	if !mixesFirst {
		add("Mixes", c.mixes)
	}
	add("Podcasts", c.podcasts)
	add("Playlists", c.playlists)
	add("Channels", c.channels)
	return out
}
