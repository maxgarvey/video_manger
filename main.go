// main.go wires together the application: parses CLI flags, opens the SQLite
// database, starts background services (session pruning, mDNS), launches the
// HTTP server, and handles graceful shutdown on SIGTERM/SIGINT.
// It also hosts small shared helpers: render(), parseIDParam(), reltime(), etc.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/maxgarvey/video_manger/hls"
	"github.com/maxgarvey/video_manger/store"
)

//go:embed templates/*
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"base":    folderLabel,
	"reltime": reltime,
	"typeColor": func(videoType string) string {
		if videoType == "" {
			return "#d1d5db" // gray for unset
		}
		if c, ok := store.VideoTypes[videoType]; ok {
			return c
		}
		// Unknown type is an error
		slog.Warn("unknown video type in template", "type", videoType)
		return "#ef4444" // red for error/unknown
	},
	"labelColor": func(label string) string {
		if label == "" {
			return ""
		}
		if c, ok := store.VideoLabelColors[label]; ok {
			return c
		}
		return ""
	},
	"ValidColorLabels": func() map[string]string { return store.VideoLabelColors },
	"add":              func(a, b int) int { return a + b },
	"mul":              func(a, b int) int { return a * b },
	"ext": func(filename string) string {
		e := filepath.Ext(filename)
		if len(e) > 1 {
			return e[1:] // strip leading dot
		}
		return e
	},
	"sort": func(vals []string) []string {
		// simple in-place sort for template use
		sorted := make([]string, len(vals))
		copy(sorted, vals)
		sort.Strings(sorted)
		return sorted
	},
	"ValidVideoTypes": func() []string {
		vals := make([]string, 0, len(store.VideoTypes))
		for k := range store.VideoTypes {
			vals = append(vals, k)
		}
		sort.Strings(vals)
		return vals
	},
	"IsValidVideoType": store.IsValidVideoType,
	// splitTagName splits "namespace:value" into parts for styled display.
	// Returns a struct with Namespace and Value; plain tags have empty Namespace.
	"splitTagName": func(name string) struct{ Namespace, Value string } {
		if i := strings.Index(name, ":"); i > 0 {
			return struct{ Namespace, Value string }{name[:i], name[i+1:]}
		}
		return struct{ Namespace, Value string }{"", name}
	},
}).ParseFS(templateFS, "templates/*.html"))

// Server tunables – change these to adjust behaviour without recompiling.
const (
	sessionTTL        = 7 * 24 * time.Hour // session cookie lifetime
	sessionPruneEvery = time.Hour          // how often to run the session pruner
	libraryPollEvery  = 60 * time.Second   // how often to re-scan directories
	convertConcurrent = 2                  // max concurrent ffmpeg/yt-dlp processes
)

// reltime formats a SQLite datetime string (UTC, "2006-01-02 15:04:05") as a
// human-readable relative duration: "just now", "5 mins ago", "yesterday", "Jan 2".
func reltime(s string) string {
	if s == "" {
		return ""
	}
	t, err := time.Parse("2006-01-02 15:04:05", s)
	if err != nil {
		return s
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		m := int(d.Minutes())
		if m == 1 {
			return "1 min ago"
		}
		return fmt.Sprintf("%d mins ago", m)
	case d < 24*time.Hour:
		h := int(d.Hours())
		if h == 1 {
			return "1 hr ago"
		}
		return fmt.Sprintf("%d hrs ago", h)
	case d < 48*time.Hour:
		return "yesterday"
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	default:
		return t.Format("Jan 2")
	}
}

// parseIDParam extracts and parses the "{id}" URL parameter as int64.
// On error it writes a 400 response and returns false.
func parseIDParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

// render executes the named template, writing a 500 on error.
// The raw template error is only logged server-side; the client receives a
// generic message so that internal paths and Go type details are not leaked.
// Cache-Control: no-store prevents stale HTMX GET responses (e.g. lookup
// modal rendered before a key was saved) from being served from browser cache.
func render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := templates.ExecuteTemplate(w, name, data); err != nil {
		slog.Error("render template failed", "template", name, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}

func main() {
	dbPath := flag.String("db", "video_manger.db", "path to SQLite database file")
	dir := flag.String("dir", "", "video directory to register on startup (optional)")
	httpPort := flag.String("http-port", "8080", "plain HTTP port (for Roku and other LAN devices)")
	httpsPort := flag.String("https-port", "8081", "HTTPS/HTTP2 port (for browser)")
	password := flag.String("password", "", "optional password to protect the UI (leave empty for no auth)")
	enableRoku := flag.Bool("enable-roku", false, "turn on Roku support the first time this library is opened")
	lanManage := flag.Bool("lan-manage", false, "let other devices on the network change the library without a password")
	exitWithParent := flag.Bool("exit-with-parent", false, "shut down when standard input closes (used by the desktop app)")
	flag.Parse()

	s, err := store.NewSQLite(*dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}

	// Derive cert/key paths from the DB location so they're co-located with
	// the data and easy to find (or replace with a CA-signed cert if desired).
	dbDir := filepath.Dir(*dbPath)
	certFile := filepath.Join(dbDir, "cert.pem")
	keyFile := filepath.Join(dbDir, "key.pem")
	if err := ensureSelfSignedCert(certFile, keyFile); err != nil {
		log.Fatalf("TLS cert setup: %v", err)
	}

	srv := &server{
		store:         s,
		port:          *httpPort, // HTTP port — used for Roku share links & /api/info
		mdnsName:      "video-manger.local",
		secureCookies: true, // always true: browser uses HTTPS
		sessions:      make(map[string]time.Time),
		syncingDirs:   make(map[int64]struct{}),
		convertSem:    make(chan struct{}, convertConcurrent),
		jobs:          make(map[string]*ytdlpJob),
		convertJobs:   make(map[string]*convertJob),
		moveJobs:      make(map[string]*bulkMoveJob),
	}
	if *password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(*password), bcrypt.DefaultCost)
		if err != nil {
			log.Fatalf("hash password: %v", err)
		}
		srv.passwordHash = hash
		slog.Info("password protection enabled")
	}

	srv.restrictLAN = !*lanManage

	// Temporary segments and extracted subtitles live beside the database.
	srv.cacheDir = filepath.Join(dbDir, "cache")
	srv.thumbDir = thumbnailDir(*dbPath)
	srv.pruneThumbnails(context.Background())
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		if mgr, err := hls.NewManager(filepath.Join(srv.cacheDir, "hls-"+*httpPort)); err != nil {
			slog.Warn("video conversion unavailable", "err", err)
		} else {
			srv.hls = mgr
			go mgr.Encoder() // probe now so the first movie starts quickly
		}
	}

	if *enableRoku {
		// Only once, so that switching it off in Settings sticks.
		if done, _ := s.GetSetting(context.Background(), "roku_auto_enabled"); done != "true" {
			if err := s.SaveSettings(context.Background(), map[string]string{"roku_enabled": "true", "roku_auto_enabled": "true"}); err != nil {
				slog.Warn("could not enable Roku support", "err", err)
			}
		}
	}

	// Restore persisted sessions so logins survive a server restart.
	if savedSessions, err := srv.store.LoadSessions(context.Background()); err == nil {
		srv.sessions = savedSessions
	}

	if *dir != "" {
		d, err := srv.store.AddDirectory(context.Background(), *dir)
		if err != nil {
			slog.Warn("could not register startup dir", "path", *dir, "err", err)
		} else {
			srv.syncDir(d)
		}
	}

	rokuEnabled, _ := s.GetSetting(context.Background(), "roku_enabled")
	if rokuEnabled == "true" {
		port, _ := strconv.Atoi(*httpPort)
		srv.sharing.advertise = func() func() { return advertiseMDNS(port) }
	}
	srv.loadServerMode(context.Background())

	checkBinaries()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *exitWithParent {
		// Windows has no SIGTERM. The desktop app holds our stdin open, so it
		// closing (even through a crash) is the signal to shut down.
		go func() {
			io.Copy(io.Discard, os.Stdin) //nolint:errcheck
			stop()
		}()
	}

	go srv.startLibraryPoller(ctx)
	go srv.startSessionPruner(ctx)
	if srv.hls != nil {
		go srv.startSubtitlePreparer(ctx)
	}
	if rokuEnabled == "true" {
		go startDiscovery(ctx, *httpPort, srv.sharing.on)
	}

	routes := srv.routes()

	// Plain HTTP — for Roku and other LAN devices that can't use self-signed certs.
	plainSrv := &http.Server{Addr: ":" + *httpPort, Handler: routes, ConnState: srv.sharing.connState}
	go func() {
		if err := plainSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("HTTP server error", "err", err)
			os.Exit(1) // without this port nothing works; let the desktop app report it
		}
	}()

	// HTTPS (HTTP/2) — for the browser; eliminates the per-host connection limit.
	tlsSrv := &http.Server{Addr: ":" + *httpsPort, Handler: routes, ConnState: srv.sharing.connState}
	go func() {
		if err := tlsSrv.ListenAndServeTLS(certFile, keyFile); err != nil && err != http.ErrServerClosed {
			slog.Error("HTTPS server error", "err", err)
		}
	}()

	slog.Info("HTTP  server started (Roku / LAN)", "url", "http://localhost:"+*httpPort)
	slog.Info("HTTPS server started (browser)", "url", "https://localhost:"+*httpsPort)
	slog.Info("NOTE: first HTTPS visit will show a cert warning — click Advanced → Proceed to accept the self-signed cert")
	if srv.sharing.on() {
		for _, addr := range localAddresses(*httpPort) {
			slog.Info("LAN address", "url", addr)
		}
	} else {
		slog.Info("server mode is off: only this computer can connect")
	}

	<-ctx.Done()
	slog.Info("shutting down")
	stop()

	// Give in-flight short requests a moment to finish, then force-close.
	// Long-lived connections (video streams, SSE) would otherwise block for
	// the full timeout, so we close immediately after the grace period.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv.sharing.set(false) // ends streams to other devices and the mDNS notice
	if srv.hls != nil {
		srv.hls.Close()
	}
	plainSrv.Shutdown(shutdownCtx) //nolint:errcheck
	if err := tlsSrv.Shutdown(shutdownCtx); err != nil {
		tlsSrv.Close() //nolint:errcheck
	}
	s.Close() //nolint:errcheck
}
