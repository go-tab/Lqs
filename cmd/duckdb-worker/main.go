package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/go-tab/lqs/internal/config"
	"github.com/go-tab/lqs/internal/engine"
	"github.com/go-tab/lqs/internal/httpapi"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	duck := engine.New(cfg)
	version, err := duck.Version(context.Background())
	if err != nil {
		log.Fatalf("open duckdb: %v", err)
	}

	if cfg.AuthToken == "" && !isLoopback(cfg.ListenAddr) {
		log.Printf("WARNING: DuckDB worker has no auth token and is not bound to loopback")
	}
	switch {
	case cfg.ExtensionDir != "":
		log.Printf("duckdb extensions: loading offline from %s", cfg.ExtensionDir)
	case cfg.AllowOnlineExtensions:
		log.Printf("WARNING: no local extension directory; online extension installation is enabled")
	default:
		log.Printf("duckdb extensions: none found locally; queries needing MySQL/Postgres/Excel will fail until `make fetch-extensions` is run")
	}

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           httpapi.New(cfg, duck).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Printf("duckdb worker listening on %s (version=%s, max_concurrent=%d, max_queue=%d, timeout=%s)",
			cfg.ListenAddr, version, cfg.MaxConcurrent, cfg.MaxQueue, cfg.QueryTimeout)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT)
	// Windows 不会产生 SIGTERM，注册了也不会被触发（只会让人误以为支持优雅退出）
	if runtime.GOOS != "windows" {
		signal.Notify(stop, syscall.SIGTERM)
	}
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}

func isLoopback(addr string) bool {
	return len(addr) >= 9 && addr[:9] == "127.0.0.1" || len(addr) >= 6 && addr[:6] == "[::1]:"
}
