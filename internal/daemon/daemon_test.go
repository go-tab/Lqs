package daemon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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
	if !strings.Contains(joined, "SET memory_limit='4GB'") ||
		!strings.Contains(joined, "SET max_temp_directory_size='4GB'") ||
		!strings.Contains(joined, "SET preserve_insertion_order=false") ||
		!strings.Contains(joined, "SET max_execution_time=600000") ||
		!strings.Contains(joined, "SET threads=") {
		t.Errorf("args missing default resource limits: %s", joined)
	}
	if strings.Index(joined, "SET memory_limit") > strings.Index(joined, "LOAD quack") {
		t.Errorf("limits must be set before quack_serve/LOAD: %s", joined)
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

func TestSuperviseProcessExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_, healthErr, stopped := supervise(ctx, cmd, time.Hour, func(context.Context) error { return nil })
	if stopped || healthErr != nil {
		t.Fatalf("stopped=%v healthErr=%v, want process exit", stopped, healthErr)
	}
}

func TestSuperviseContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "sleep", "30")
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, healthErr, stopped := supervise(ctx, cmd, time.Hour, func(context.Context) error { return nil })
	if !stopped || healthErr != nil {
		t.Fatalf("stopped=%v healthErr=%v, want clean stop on ctx cancel", stopped, healthErr)
	}
}

func TestSuperviseProbeFailureKillsProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	want := errors.New("quack 服务失活")
	_, healthErr, stopped := supervise(ctx, cmd, 10*time.Millisecond, func(context.Context) error { return want })
	if stopped {
		t.Fatal("stopped=true, want probe failure")
	}
	if !errors.Is(healthErr, want) {
		t.Fatalf("healthErr=%v, want %v", healthErr, want)
	}
	if cmd.ProcessState == nil || cmd.ProcessState.Success() {
		t.Fatal("进程应在探活失败后被终止")
	}
}

func TestDefaultLimits(t *testing.T) {
	mem, temp, threads := DefaultLimits()
	if mem != "4GB" || temp != "4GB" {
		t.Fatalf("limits = %q/%q, want 4GB/4GB", mem, temp)
	}
	if threads < 1 || threads > 4 {
		t.Fatalf("threads = %d, want 1..4", threads)
	}
}

// useTempInstanceLock 把单例锁换到测试临时目录，避免互相干扰与污染真实临时目录。
func useTempInstanceLock(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "lock")
	orig := instanceLockPath
	instanceLockPath = func() string { return dir }
	t.Cleanup(func() { instanceLockPath = orig })
	return dir
}

func TestAcquireInstanceRejectsSecondDaemon(t *testing.T) {
	useTempInstanceLock(t)
	first, previous, err := acquireInstance()
	if err != nil {
		t.Fatalf("acquireInstance failed: %v", err)
	}
	if previous != nil {
		t.Fatalf("previous = %+v, want nil on first acquire", previous)
	}
	defer first.release()

	if _, _, err := acquireInstance(); err == nil || !strings.Contains(err.Error(), "拒绝启动第二个引擎") {
		t.Fatalf("第二个守护应被拒绝，得到: %v", err)
	}
	first.release()
	third, _, err := acquireInstance()
	if err != nil {
		t.Fatalf("释放后应可再次获取: %v", err)
	}
	third.release()
}

func TestAcquireInstanceReclaimsStaleState(t *testing.T) {
	useTempInstanceLock(t)
	stale := &instanceLock{dir: instanceLockPath()}
	if err := os.MkdirAll(stale.dir, 0700); err != nil {
		t.Fatal(err)
	}
	// 一个已不存在的属主与遗留引擎记录，模拟主进程被强杀。
	if err := stale.save(instanceState{OwnerPID: 2147483647, EnginePID: 2147483646, Port: 9495, CLI: "/opt/duckdb"}); err != nil {
		t.Fatal(err)
	}
	lock, previous, err := acquireInstance()
	if err != nil {
		t.Fatalf("acquireInstance failed: %v", err)
	}
	defer lock.release()
	if previous == nil || previous.EnginePID != 2147483646 || previous.Port != 9495 {
		t.Fatalf("previous = %+v, want 遗留引擎状态", previous)
	}
}

func TestSelectPortSkipsPlainTCPService(t *testing.T) {
	useTempInstanceLock(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	start := ln.Addr().(*net.TCPAddr).Port
	// 普通 TCP 占用不视为 Quack 服务，应递增到下一个端口。
	got, err := selectPort(context.Background(), Config{}, start, start+2, nil)
	if err != nil {
		t.Fatalf("selectPort failed: %v", err)
	}
	if got != start+1 {
		t.Fatalf("port = %d, want %d", got, start+1)
	}
}

func TestSelectPortRefusesForeignQuackService(t *testing.T) {
	useTempInstanceLock(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("DuckDB Quack RPC endpoint"))
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	start := ln.Addr().(*net.TCPAddr).Port

	var events []string
	cfg := Config{OnEvent: func(kind, _ string) { events = append(events, kind) }}
	_, err = selectPort(context.Background(), cfg, start, start+5, nil)
	if err == nil || !strings.Contains(err.Error(), "拒绝启动第二个分析引擎") {
		t.Fatalf("应拒绝启动，得到: %v", err)
	}
	if len(events) != 1 || events[0] != "foreign_service" {
		t.Fatalf("events = %v, want [foreign_service]", events)
	}
}

func TestIsQuackEndpoint(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if isQuackEndpoint(context.Background(), port) {
		t.Fatal("普通 TCP 监听不应被识别为 Quack 服务")
	}
	_ = ln.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("DuckDB Quack RPC endpoint"))
	})
	quackLn, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(quackLn) }()
	defer srv.Close()
	if !isQuackEndpoint(context.Background(), port) {
		t.Fatal("自描述端点应被识别为 Quack 服务")
	}
}

func TestTerminateProcessKillsGroup(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	terminateProcess(cmd)
	_ = cmd.Wait()
	if cmd.ProcessState == nil || cmd.ProcessState.Success() {
		t.Fatal("进程组终止后进程应非正常退出")
	}
}

func TestAsInt64AndDirSize(t *testing.T) {
	for in, want := range map[interface{}]int64{
		int64(42): 42, int(7): 7, float64(9): 9, "123": 123, nil: 0,
	} {
		if got := asInt64(in); got != want {
			t.Errorf("asInt64(%v) = %d, want %d", in, got, want)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.tmp"), []byte("12345"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := dirSize(dir); got != 5 {
		t.Fatalf("dirSize = %d, want 5", got)
	}
}
