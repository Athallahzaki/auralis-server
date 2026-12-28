package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"auralisserver/internal/api"
	"auralisserver/internal/config"
	"auralisserver/internal/logger"
	"auralisserver/internal/media"
	"auralisserver/internal/store"
	"auralisserver/internal/ytm"
)

func main() {
	cfg := config.Load()
	slog.SetDefault(logger.Setup(cfg))

	for _, d := range []string{
		cfg.DataDir,
		filepath.Join(cfg.CacheDir, "audio"),
		filepath.Join(cfg.CacheDir, "tmp"),
		filepath.Join(cfg.CacheDir, "warm"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			slog.Error("cannot create dir", "dir", d, "err", err)
			os.Exit(1)
		}
	}
	// Leftover partial transcodes from a previous crash.
	if old, _ := filepath.Glob(filepath.Join(cfg.CacheDir, "tmp", "*.part")); len(old) > 0 {
		for _, f := range old {
			os.Remove(f)
		}
	}
	for _, bin := range []string{cfg.YtDlp, cfg.FFmpeg} {
		if _, err := exec.LookPath(bin); err != nil {
			slog.Warn("required binary not found in PATH", "bin", bin)
		}
	}

	st, err := store.Open(filepath.Join(cfg.DataDir, "sqlite.db"))
	if err != nil {
		slog.Error("database init failed", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	yt := ytm.New(cfg.YTHL, cfg.YTGL, cfg.YTPageID)
	med := media.New(cfg, st)
	srvHandler := api.New(cfg, st, yt, med)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go med.EvictLoop(ctx)

	// No WriteTimeout: audio streams are long-lived.
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           logger.RequestMiddleware(srvHandler.Routes()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		slog.Info("server listening", "addr", srv.Addr, "web_dir", cfg.WebDir,
			"yt_hl", cfg.YTHL, "yt_gl", cfg.YTGL, "cache_threshold", cfg.Threshold,
			"max_cache_bytes", cfg.MaxCacheBytes, "max_tracks", cfg.MaxTracks)
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			slog.Error("server error", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	slog.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
}
