package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rootisgod/passgo-web/internal/api"
	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

var (
	Version   = "dev"
	BuildTime = "unknown"
	GitCommit = "unknown"
)

//go:embed all:frontend
var frontendFS embed.FS

//go:embed cloud-init/*.yml
var builtinTemplatesFS embed.FS

// A port flag applies to this process only. Preserve the configured interface.
func listenAddress(configured string, port int) string {
	if port > 0 {
		host, _, err := net.SplitHostPort(configured)
		if err != nil {
			host = "127.0.0.1"
		}
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	if !strings.Contains(configured, ":") {
		return ":" + configured
	}
	return configured
}

func main() {
	var (
		port       int
		configPath string
		showVer    bool
		username   string
		password   string
	)

	flag.IntVar(&port, "port", 0, "Listen port (overrides config)")
	flag.StringVar(&configPath, "config", config.DefaultConfigPath(), "Config file path")
	flag.BoolVar(&showVer, "version", false, "Print version and exit")
	flag.StringVar(&username, "username", "", "Login username (overrides config)")
	flag.StringVar(&password, "password", "", "Login password (overrides config)")
	flag.Parse()

	if showVer {
		fmt.Printf("PassGo Web %s (built %s, commit %s)\n", Version, BuildTime, GitCommit)
		os.Exit(0)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// Load or create config
	cfg, err := config.Load(configPath)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Error("failed to load config", "path", configPath, "err", err)
			os.Exit(1)
		}
		logger.Info("no config found, creating default", "path", configPath)
		initialPassword := password
		if initialPassword == "" {
			initialPassword, err = config.GeneratePassword()
			if err != nil {
				logger.Error("generate initial password", "err", err)
				os.Exit(1)
			}
			// This is the only time the initial credential is shown; config stores its hash.
			initialUsername := username
			if initialUsername == "" {
				initialUsername = "admin"
			}
			fmt.Printf("Initial login: %s / %s\n", initialUsername, initialPassword)
		}
		cfg, err = config.CreateDefaultForUser(configPath, username, initialPassword)
		if err != nil {
			logger.Error("failed to create config", "err", err)
			os.Exit(1)
		}
		// These flags initialized the saved credentials. Avoid hashing twice.
		username, password = "", ""
	}

	// Auto-migrate plaintext passwords to bcrypt (plaintext login no longer supported)
	if migrated, err := config.MigratePassword(cfg, configPath); err != nil {
		logger.Warn("failed to migrate password to bcrypt", "err", err)
	} else if migrated {
		logger.Info("migrated plaintext password to bcrypt hash")
	}

	if err := cfg.SetLoginOverride(username, password); err != nil {
		logger.Error("failed to apply login overrides", "err", err)
		os.Exit(1)
	}

	// Create multipass client
	mp := multipass.NewClient(logger)

	staticFS := embeddedFrontend(frontendFS)
	if staticFS == nil {
		logger.Warn("no embedded frontend found, API-only mode")
	}

	// Create and start server
	srv := api.NewServer(mp, cfg, configPath, logger, Version, BuildTime, GitCommit, builtinTemplatesFS)
	handler := srv.Handler(staticFS)

	listen := listenAddress(cfg.Listen, port)

	fmt.Printf("PassGo Web %s\n", Version)
	fmt.Printf("Config: %s\n", configPath)
	fmt.Printf("Listening on http://%s\n", listen)

	// Explicit server with timeouts. No WriteTimeout: shell WebSockets and
	// LLM chat SSE are long-lived writes; per-request timeouts handle those.
	httpSrv := &http.Server{
		Addr:              listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// Graceful shutdown: drain in-flight requests before killing PTYs, scheduler, eventlog.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-sigCh
		logger.Info("shutting down...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			logger.Warn("http shutdown error", "err", err)
		}
		srv.Shutdown()
	}()

	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server failed", "err", err)
		os.Exit(1)
	}
	<-shutdownDone
}

// A clean checkout has no Vite output. The server can still run in
// API-only mode for the development proxy and backend tests.
func embeddedFrontend(files fs.FS) http.Handler {
	dist, err := fs.Sub(files, "frontend/dist")
	if err != nil {
		return nil
	}
	if _, err := fs.Stat(dist, "index.html"); err != nil {
		return nil
	}
	return spaHandler(http.FileServerFS(dist), dist)
}

// Serve the SPA entry point for client-side routes. Missing built assets
// must return 404 so browsers don't parse index.html as a script.
func spaHandler(fileServer http.Handler, fsys fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		path := r.URL.Path
		if path == "/" || strings.HasPrefix(path, "/assets/") {
			fileServer.ServeHTTP(w, r)
			return
		}

		// Strip leading slash for fs.Stat
		cleanPath := strings.TrimPrefix(path, "/")
		if _, err := fs.Stat(fsys, cleanPath); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}

		// File not found — serve index.html for SPA routing
		r = r.Clone(r.Context())
		r.URL.Path = "/"
		fileServer.ServeHTTP(w, r)
	})
}
