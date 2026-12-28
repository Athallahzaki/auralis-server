package media

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type limitedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *limitedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.b.Len() < 4096 {
		l.b.Write(p)
	}
	return len(p), nil
}

func (l *limitedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(l.b.String())
}

// pipeline: yt-dlp (best audio, no video) -> ffmpeg (Opus in Ogg) -> out.
type pipeline struct {
	out    *bufio.Reader
	cancel context.CancelFunc
	wait   func() error
}

func (m *Manager) startPipeline(ctx context.Context, id string) (*pipeline, error) {
	select {
	case m.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var once sync.Once
	release := func() { once.Do(func() { <-m.sem }) }

	cctx, cancel := context.WithCancel(ctx)
	fail := func(err error) (*pipeline, error) { cancel(); release(); return nil, err }

	args := append([]string{}, m.cfg.ExtraArgs...)
	args = append(args, "-f", "bestaudio/best", "--no-playlist", "--no-warnings", "-q", "-o", "-",
		"https://music.youtube.com/watch?v="+id)
	pr, pw, err := os.Pipe()
	if err != nil {
		return fail(err)
	}

	dl := exec.CommandContext(cctx, m.cfg.YtDlp, args...)
	dlErr := &limitedBuf{}
	dl.Stderr = dlErr
	dl.Stdout = pw

	ff := exec.CommandContext(cctx, m.cfg.FFmpeg, "-hide_banner", "-loglevel", "error",
		"-i", "pipe:0", "-vn", "-map", "0:a:0", "-c:a", "libopus",
		"-b:a", m.cfg.Bitrate, "-vbr", "on", "-f", "ogg", "pipe:1")
	ffErr := &limitedBuf{}
	ff.Stderr = ffErr
	ff.Stdin = pr
	ffOut, err := ff.StdoutPipe()
	if err != nil {
		pr.Close()
		pw.Close()
		return fail(err)
	}

	if err := dl.Start(); err != nil {
		pr.Close()
		pw.Close()
		return fail(fmt.Errorf("start yt-dlp: %w", err))
	}
	pw.Close()
	if err := ff.Start(); err != nil {
		pr.Close()
		cancel()
		dl.Wait()
		release()
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	pr.Close()

	p := &pipeline{out: bufio.NewReaderSize(ffOut, 64<<10), cancel: cancel}
	p.wait = func() error {
		defer release()
		defer cancel()
		e1 := ff.Wait()
		if e1 != nil {
			cancel()
		}
		e2 := dl.Wait()
		if e1 != nil {
			return fmt.Errorf("ffmpeg: %v: %s", e1, ffErr.String())
		}
		if e2 != nil {
			return fmt.Errorf("yt-dlp: %v: %s", e2, dlErr.String())
		}
		return nil
	}

	if _, err := p.out.Peek(1); err != nil {
		cancel()
		werr := p.wait()
		return nil, fmt.Errorf("no audio produced: %v", werr)
	}
	return p, nil
}

// EnsureFile returns a complete Opus file for the track (cached, warm or freshly
// transcoded). Concurrent callers share one transcode.
func (m *Manager) EnsureFile(ctx context.Context, id string) (string, error) {
	if p, ok := m.CachedPath(id); ok {
		return p, nil
	}
	warm := m.WarmPath(id)
	if st, err := os.Stat(warm); err == nil && st.Size() > 0 {
		now := time.Now()
		os.Chtimes(warm, now, now)
		return warm, nil
	}
	m.jobsMu.Lock()
	j, running := m.jobs[id]
	if !running {
		j = &job{done: make(chan struct{})}
		m.jobs[id] = j
		go m.runJob(id, warm, j)
	}
	m.jobsMu.Unlock()
	select {
	case <-j.done:
		return j.path, j.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (m *Manager) runJob(id, dst string, j *job) {
	defer func() {
		close(j.done)
		m.jobsMu.Lock()
		delete(m.jobs, id)
		m.jobsMu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	start := time.Now()
	p, err := m.startPipeline(ctx, id)
	if err != nil {
		j.err = err
		return
	}
	tmp, err := os.CreateTemp(m.tmpDir(), id+"-*.part")
	if err != nil {
		p.cancel()
		p.wait()
		j.err = err
		return
	}
	_, cerr := io.Copy(tmp, p.out)
	if cerr != nil {
		p.cancel()
	}
	werr := p.wait()
	tmp.Close()
	if cerr != nil || werr != nil {
		os.Remove(tmp.Name())
		j.err = fmt.Errorf("transcode failed: copy=%v wait=%v", cerr, werr)
		return
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		os.Remove(tmp.Name())
		j.err = err
		return
	}
	j.path = dst
	slog.Info("transcoded", "id", id, "dur", time.Since(start).Round(time.Millisecond))
}

func (m *Manager) ServeFile(w http.ResponseWriter, r *http.Request, id string, download bool, writeErr func(http.ResponseWriter, int, string)) {
	var f *os.File
	for attempt := 0; attempt < 2; attempt++ {
		path, err := m.EnsureFile(r.Context(), id)
		if err != nil {
			slog.Error("could not prepare audio", "id", id, "err", err)
			writeErr(w, 502, "could not fetch audio")
			return
		}
		f, err = os.Open(path)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || attempt == 1 {
			writeErr(w, 500, "file error")
			return
		}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeErr(w, 500, "file error")
		return
	}
	if rg := r.Header.Get("Range"); rg == "" || strings.HasPrefix(rg, "bytes=0-") {
		m.TouchAccess(id)
	}
	if download {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.opus"`, id))
	}
	w.Header().Set("Content-Type", "audio/ogg")
	http.ServeContent(w, r, id+".opus", st.ModTime(), f)
}

type flushWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func (fw flushWriter) Write(p []byte) (int, error) {
	n, err := fw.w.Write(p)
	if fw.f != nil {
		fw.f.Flush()
	}
	return n, err
}

type softWriter struct {
	f   *os.File
	bad bool
}

func (sw *softWriter) Write(p []byte) (int, error) {
	if !sw.bad {
		if _, err := sw.f.Write(p); err != nil {
			sw.bad = true
			slog.Warn("temp write failed, track will not be cached", "err", err)
		}
	}
	return len(p), nil
}

func (m *Manager) ServeLive(w http.ResponseWriter, r *http.Request, id string, writeErr func(http.ResponseWriter, int, string)) {
	w.Header().Set("Content-Type", "audio/ogg")
	if p, ok := m.CachedPath(id); ok {
		m.touchTrack(id)
		slog.Debug("serving from cache", "id", id)
		http.ServeFile(w, r, p)
		return
	}

	start := time.Now()
	p, err := m.startPipeline(r.Context(), id)
	if err != nil {
		slog.Error("pipeline failed", "id", id, "err", err)
		writeErr(w, 502, "could not fetch audio")
		return
	}
	defer p.cancel()

	var dst io.Writer
	var soft *softWriter
	tmp, terr := os.CreateTemp(m.tmpDir(), id+"-*.part")
	fl, _ := w.(http.Flusher)
	if terr == nil {
		soft = &softWriter{f: tmp}
		dst = io.MultiWriter(flushWriter{w, fl}, soft)
	} else {
		dst = flushWriter{w, fl}
	}

	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	n, cerr := io.Copy(dst, p.out)
	if cerr != nil {
		p.cancel()
	}
	werr := p.wait()
	ok := cerr == nil && werr == nil && r.Context().Err() == nil
	slog.Info("stream finished", "id", id, "bytes", n, "complete", ok, "dur", time.Since(start).Round(time.Millisecond))

	if tmp != nil {
		tmp.Close()
		if ok && !soft.bad {
			m.recordFullStream(id, tmp.Name())
		} else {
			os.Remove(tmp.Name())
		}
	}
}
