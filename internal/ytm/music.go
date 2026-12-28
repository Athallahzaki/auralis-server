package ytm

import (
	"sort"
	"strings"
)

func dig(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[k]
		case int:
			a, ok := v.([]any)
			if !ok || k < 0 || k >= len(a) {
				return nil
			}
			v = a[k]
		}
	}
	return v
}

func str(v any) string { s, _ := v.(string); return s }

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func runsText(v any) string {
	runs, _ := dig(v, "runs").([]any)
	var sb strings.Builder
	for _, r := range runs {
		sb.WriteString(str(dig(r, "text")))
	}
	return sb.String()
}

func findThumb(v any) string {
	switch t := v.(type) {
	case map[string]any:
		if th, ok := t["thumbnails"].([]any); ok && len(th) > 0 {
			return str(dig(th[len(th)-1], "url"))
		}
		for _, k := range sortedKeys(t) {
			if u := findThumb(t[k]); u != "" {
				return u
			}
		}
	case []any:
		for _, c := range t {
			if u := findThumb(c); u != "" {
				return u
			}
		}
	}
	return ""
}

func kindFromBrowseID(id string) string {
	switch {
	case strings.HasPrefix(id, "UC"):
		return "artist"
	case strings.HasPrefix(id, "MPRE"):
		return "album"
	case strings.HasPrefix(id, "VL"), strings.HasPrefix(id, "PL"):
		return "playlist"
	}
	return ""
}

func parseResponsive(m map[string]any) *Item {
	vid := str(dig(m, "playlistItemData", "videoId"))
	if vid == "" {
		vid = str(dig(m, "overlay", "musicItemThumbnailOverlayRenderer", "content",
			"musicPlayButtonRenderer", "playNavigationEndpoint", "watchEndpoint", "videoId"))
	}
	col := func(i int) string {
		return runsText(dig(m, "flexColumns", i, "musicResponsiveListItemFlexColumnRenderer", "text"))
	}
	it := &Item{Title: col(0), Subtitle: col(1), Thumb: findThumb(m["thumbnail"]), Duration: responsiveDuration(m)}
	if vid != "" {
		it.Type, it.ID = "song", vid
		return it
	}
	bid := str(dig(m, "navigationEndpoint", "browseEndpoint", "browseId"))
	if k := kindFromBrowseID(bid); k != "" {
		it.Type, it.ID = k, bid
		return it
	}
	return nil
}

func parseTwoRow(m map[string]any) *Item {
	it := &Item{Title: runsText(m["title"]), Subtitle: runsText(m["subtitle"]), Thumb: findThumb(m["thumbnailRenderer"])}
	if vid := str(dig(m, "navigationEndpoint", "watchEndpoint", "videoId")); vid != "" {
		it.Type, it.ID = "song", vid
		return it
	}
	if pid := str(dig(m, "navigationEndpoint", "watchPlaylistEndpoint", "playlistId")); pid != "" {
		it.Type, it.ID = "playlist", pid
		return it
	}
	bid := str(dig(m, "navigationEndpoint", "browseEndpoint", "browseId"))
	if k := kindFromBrowseID(bid); k != "" {
		it.Type, it.ID = k, bid
		return it
	}
	return nil
}

func parseContents(v any) []Item {
	arr, _ := v.([]any)
	var items []Item
	for _, el := range arr {
		m, _ := el.(map[string]any)
		var it *Item
		if r, ok := m["musicResponsiveListItemRenderer"].(map[string]any); ok {
			it = parseResponsive(r)
		} else if r, ok := m["musicTwoRowItemRenderer"].(map[string]any); ok {
			it = parseTwoRow(r)
		}
		if it != nil && it.ID != "" {
			items = append(items, *it)
		}
	}
	return items
}

func collectSections(v any, out *[]Section) {
	switch t := v.(type) {
	case map[string]any:
		if sh, ok := t["musicCarouselShelfRenderer"].(map[string]any); ok {
			title := runsText(dig(sh, "header", "musicCarouselShelfBasicHeaderRenderer", "title"))
			if items := parseContents(sh["contents"]); len(items) > 0 {
				*out = append(*out, Section{Title: title, Items: items})
			}
			return
		}
		for _, key := range []string{"musicShelfRenderer", "musicPlaylistShelfRenderer"} {
			if sh, ok := t[key].(map[string]any); ok {
				title := runsText(sh["title"])
				if title == "" && key == "musicPlaylistShelfRenderer" {
					title = "Tracks"
				}
				if items := parseContents(sh["contents"]); len(items) > 0 {
					*out = append(*out, Section{Title: title, Items: items})
				}
				return
			}
		}
		if g, ok := t["gridRenderer"].(map[string]any); ok {
			if items := parseContents(g["items"]); len(items) > 0 {
				*out = append(*out, Section{Title: "Library", Items: items})
			}
			return
		}
		for _, k := range sortedKeys(t) {
			collectSections(t[k], out)
		}
	case []any:
		for _, c := range t {
			collectSections(c, out)
		}
	}
}
