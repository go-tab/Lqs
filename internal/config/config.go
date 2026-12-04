package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config is the runtime configuration for the DuckDB worker.
type Config struct {
	ListenAddr       string
	AuthToken        string
	ExtensionDir     string
	MaxConcurrent    int
	MaxQueue         int
	QueryTimeout     time.Duration
	MaxRows          int
	MemoryLimit      string
	Threads          int
	TempDir          string
	AllowedFileRoots []string
	AllowWriteSQL    bool
	// AllowOnlineExtensions permits INSTALL from DuckDB's repository at runtime.
	// It is off by default: extensions should be pre-downloaded with make fetch-extensions.
	AllowOnlineExtensions bool
}

// Load reads configuration from environment variables with safe defaults for local POC use.
func Load() (Config, error) {
	cfg := Config{
		ListenAddr:            envString("DUCKDB_WORKER_LISTEN", "127.0.0.1:9010"),
		AuthToken:             envString("DUCKDB_WORKER_TOKEN", ""),
		ExtensionDir:          envString("DUCKDB_EXTENSION_DIR", resolveExtensionDir()),
		MaxConcurrent:         envInt("DUCKDB_MAX_CONCURRENT", 2),
		MaxQueue:              envInt("DUCKDB_MAX_QUEUE", 8),
		QueryTimeout:          envDuration("DUCKDB_QUERY_TIMEOUT", 30*time.Second),
		MaxRows:               envInt("DUCKDB_MAX_ROWS", 5000),
		MemoryLimit:           envString("DUCKDB_MEMORY_LIMIT", "2GB"),
		Threads:               envInt("DUCKDB_THREADS", 2),
		TempDir:               envString("DUCKDB_TEMP_DIR", ""),
		AllowedFileRoots:      envList("DUCKDB_FILE_ROOTS"),
		AllowWriteSQL:         envBool("DUCKDB_ALLOW_WRITE_SQL", false),
		AllowOnlineExtensions: envBool("DUCKDB_ALLOW_ONLINE_EXTENSIONS", false),
	}

	if cfg.MaxConcurrent < 1 {
		return Config{}, fmt.Errorf("DUCKDB_MAX_CONCURRENT must be >= 1")
	}
	if cfg.MaxQueue < 0 {
		return Config{}, fmt.Errorf("DUCKDB_MAX_QUEUE must be >= 0")
	}
	if cfg.QueryTimeout <= 0 {
		return Config{}, fmt.Errorf("DUCKDB_QUERY_TIMEOUT must be > 0")
	}
	if cfg.MaxRows < 1 {
		return Config{}, fmt.Errorf("DUCKDB_MAX_ROWS must be >= 1")
	}
	if cfg.Threads < 1 {
		return Config{}, fmt.Errorf("DUCKDB_THREADS must be >= 1")
	}
	return cfg, nil
}

// resolveExtensionDir looks for a pre-downloaded extension root next to the
// working directory or the worker binary. Returning the absolute path keeps the
// setting stable when the process working directory changes.
func resolveExtensionDir() string {
	candidates := []string{"extensions"}
	if executable, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(executable), "extensions"))
	}
	for _, candidate := range candidates {
		if !hasExtensionFiles(candidate) {
			continue
		}
		if absolute, err := filepath.Abs(candidate); err == nil {
			return filepath.Clean(absolute)
		}
		return filepath.Clean(candidate)
	}
	return ""
}

// hasExtensionFiles matches DuckDB's on-disk layout: <root>/<version>/<platform>/*.duckdb_extension.
func hasExtensionFiles(root string) bool {
	matches, err := filepath.Glob(filepath.Join(root, "*", "*", "*.duckdb_extension"))
	return err == nil && len(matches) > 0
}

func envString(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func envDuration(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return fallback
	}
	return value
}

func envBool(key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return value
}

func envList(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			values = append(values, value)
		}
	}
	return values
}
