package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port          string
	DataDir       string
	CacheDir      string
	WebDir        string
	Threshold     int
	MaxCacheBytes int64
	MaxTracks     int
	MaxTranscodes int
	EvictEvery    time.Duration
	LogLevel      string
	RegKey        string
	Bitrate       string
	YtDlp         string
	FFmpeg        string
	ExtraArgs     []string
	YTHL          string
	YTGL          string
	YTPageID      string
}

func env(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(env(k, "")); err == nil {
		return v
	}
	return d
}

// Load reads .env (if present) and parses server configuration from environment
// variables with sensible defaults.
func Load() Config {
	LoadDotEnv(".env")

	gb, err := strconv.ParseFloat(env("MAX_CACHE_GB", "20"), 64)
	if err != nil {
		gb = 20
	}
	every, err := time.ParseDuration(env("EVICT_INTERVAL", "10m"))
	if err != nil || every <= 0 {
		every = 10 * time.Minute
	}
	maxTranscodes := envInt("MAX_TRANSCODES", 4)
	if maxTranscodes < 1 {
		maxTranscodes = 1
	}

	return Config{
		Port:          env("PORT", "8080"),
		DataDir:       env("DATA_DIR", "./data"),
		CacheDir:      env("CACHE_DIR", "./cache"),
		WebDir:        env("WEB_DIR", "./web"),
		Threshold:     envInt("CACHE_THRESHOLD", 3),
		MaxCacheBytes: int64(gb * (1 << 30)),
		MaxTracks:     envInt("MAX_CACHE_TRACKS", 5000),
		MaxTranscodes: maxTranscodes,
		EvictEvery:    every,
		LogLevel:      env("LOG_LEVEL", "info"),
		RegKey:        os.Getenv("REGISTRATION_KEY"),
		Bitrate:       env("OPUS_BITRATE", "96k"),
		YtDlp:         env("YTDLP_PATH", "yt-dlp"),
		FFmpeg:        env("FFMPEG_PATH", "ffmpeg"),
		ExtraArgs:     strings.Fields(os.Getenv("YTDLP_EXTRA_ARGS")),
		YTHL:          env("YT_HL", "en"),
		YTGL:          env("YT_GL", "US"),
		YTPageID:      env("YT_PAGE_ID", ""),
	}
}
