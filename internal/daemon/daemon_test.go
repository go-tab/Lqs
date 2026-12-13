package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseEnvFile(t *testing.T) {
	content := `# comment
LQS_PLATFORM=osx_arm64
LQS_DUCKDB_VERSION=v2.0.1
LQS_CLI=bin/duckdb/v2.0.1/osx_arm64/duckdb
LQS_EXT_DIR=extensions/duckdb
LQS_LOADER=
LQS_LIB_DIR=
LQS_ODBC_CONF=
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "lqs.env")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	vars, err := parseEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if vars["LQS_PLATFORM"] != "osx_arm64" {
		t.Errorf("LQS_PLATFORM = %q, want osx_arm64", vars["LQS_PLATFORM"])
	}
	if vars["LQS_CLI"] != "bin/duckdb/v2.0.1/osx_arm64/duckdb" {
		t.Errorf("LQS_CLI = %q", vars["LQS_CLI"])
	}
	if vars["LQS_LOADER"] != "" {
		t.Errorf("LQS_LOADER = %q, want empty", vars["LQS_LOADER"])
	}
}

func TestEngineFromBundle(t *testing.T) {
	tmp := t.TempDir()
	cliDir := filepath.Join(tmp, "bin", "duckdb", "v2.0.1", "osx_arm64")
	if err := os.MkdirAll(cliDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "duckdb"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	envContent := `LQS_PLATFORM=osx_arm64
LQS_DUCKDB_VERSION=v2.0.1
LQS_CLI=bin/duckdb/v2.0.1/osx_arm64/duckdb
LQS_EXT_DIR=extensions/duckdb
`
	envPath := filepath.Join(tmp, "lqs.env")
	if err := os.WriteFile(envPath, []byte(envContent), 0600); err != nil {
		t.Fatal(err)
	}

	eng, err := EngineFromBundle(envPath)
	if err != nil {
		t.Fatalf("EngineFromBundle failed: %v", err)
	}
	if eng.Platform != "osx_arm64" {
		t.Errorf("Platform = %q, want osx_arm64", eng.Platform)
	}
	if eng.DuckDBVersion != "v2.0.1" {
		t.Errorf("DuckDBVersion = %q, want v2.0.1", eng.DuckDBVersion)
	}
	if !strings.HasSuffix(eng.CLI, "bin/duckdb/v2.0.1/osx_arm64/duckdb") {
		t.Errorf("CLI = %q", eng.CLI)
	}
	if eng.ExtDir == "" {
		t.Error("ExtDir should not be empty")
	}
}

func TestEngineFromBundleMissingCLI(t *testing.T) {
	tmp := t.TempDir()
	envPath := filepath.Join(tmp, "lqs.env")
	if err := os.WriteFile(envPath, []byte("LQS_CLI=bin/duckdb/v2.0.1/osx_arm64/duckdb\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := EngineFromBundle(envPath); err == nil {
		t.Error("expected error for missing CLI file")
	}
}

func TestRunEmptyTokenUsesDefault(t *testing.T) {
	// token 为空时不再 fail-closed，而是使用默认 token 继续启动。
	// 测试环境没有可用引擎，应返回引擎解析错误而非 token 错误。
	err := Run(context.Background(), Config{Token: ""})
	if err == nil {
		t.Fatal("expected error when no engine available")
	}
	if strings.Contains(err.Error(), "fail-closed") {
		t.Errorf("should not fail-closed on empty token, got: %v", err)
	}
}

func TestRunWhitespaceTokenUsesDefault(t *testing.T) {
	err := Run(context.Background(), Config{Token: "   "})
	if err == nil {
		t.Fatal("expected error when no engine available")
	}
	if strings.Contains(err.Error(), "fail-closed") {
		t.Errorf("should not fail-closed on whitespace token, got: %v", err)
	}
}

func TestResolveEngineExplicitBin(t *testing.T) {
	// LQS_DUCKDB_BIN 优先级最高：即使 PATH 和 lqs.env 都有引擎，也应先用显式指定的。
	tmp := t.TempDir()
	binPath := filepath.Join(tmp, "my-duckdb")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("LQS_DUCKDB_BIN", binPath)
	t.Setenv("LQS_ENV_FILE", "") // 确保不走 lqs.env

	eng, err := ResolveEngine()
	if err != nil {
		t.Fatalf("ResolveEngine failed: %v", err)
	}
	if eng.CLI != binPath {
		t.Errorf("CLI = %q, want %q", eng.CLI, binPath)
	}
}

func TestResolveEngineExplicitBinNotFound(t *testing.T) {
	// LQS_DUCKDB_BIN 指向不存在的文件时，应回退到 PATH / lqs.env。
	tmp := t.TempDir()
	binPath := filepath.Join(tmp, "nonexistent-duckdb")
	t.Setenv("LQS_DUCKDB_BIN", binPath)
	t.Setenv("LQS_ENV_FILE", "")

	// 由于 PATH 里可能没有 duckdb 且 lqs.env 不存在，ResolveEngine 应返回错误。
	_, err := ResolveEngine()
	if err == nil {
		t.Fatal("expected error when no engine available")
	}
}

func TestBuildQuackArgs(t *testing.T) {
	eng := &Engine{ExtDir: "/opt/lqs/extensions/duckdb"}
	args := buildQuackArgs(eng, "my-secret-token", 9494)

	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "SET extension_directory='/opt/lqs/extensions/duckdb'") {
		t.Errorf("args missing extension_directory: %s", joined)
	}
	if !strings.Contains(joined, "LOAD quack") {
		t.Errorf("args missing LOAD quack: %s", joined)
	}
	if !strings.Contains(joined, "LOAD excel") {
		t.Errorf("args missing LOAD excel: %s", joined)
	}
	if !strings.Contains(joined, "quack_serve('quack:127.0.0.1:9494'") {
		t.Errorf("args missing quack_serve with 127.0.0.1:9494: %s", joined)
	}
	if !strings.Contains(joined, "token => 'my-secret-token'") {
		t.Errorf("args missing token: %s", joined)
	}
	if !strings.Contains(joined, "allow_other_hostname => true") {
		t.Errorf("args missing allow_other_hostname: %s", joined)
	}
	if strings.Contains(joined, "-serve") {
		t.Errorf("args should not use -serve (use quack_serve function): %s", joined)
	}
}

func TestBuildQuackArgsNoExtDir(t *testing.T) {
	eng := &Engine{}
	args := buildQuackArgs(eng, "tok", 9494)
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "SET extension_directory") {
		t.Errorf("should not set extension_directory when ExtDir is empty: %s", joined)
	}
}
