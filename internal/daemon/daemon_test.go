package daemon

import (
	"context"
	"errors"
	"fmt"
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
	instanceLockPath = func(_ string, _ int) string { return dir }
	t.Cleanup(func() { instanceLockPath = orig })
	return dir
}

// 真实锁路径按实例域派生：不同 CLI 路径或不同起始端口互不阻挡，同域可重复计算。
func TestInstanceLockPathScopesDomains(t *testing.T) {
	orig := instanceLockPath
	defer func() { instanceLockPath = orig }()
	path := func(cli string, port int) string { return orig(cli, port) }
	base := path("/opt/prod/duckdb", 9495)
	if base != path("/opt/prod/duckdb", 9495) {
		t.Fatal("同一实例域的锁路径应稳定")
	}
	for _, other := range []struct {
		cli  string
		port int
	}{
		{"/opt/test/duckdb", 9495},
		{"/opt/prod/duckdb", 9595},
	} {
		if got := path(other.cli, other.port); got == base {
			t.Fatalf("实例域 (%s, %d) 不应共用锁 %s", other.cli, other.port, base)
		}
	}
}

func TestAcquireInstanceRejectsSecondDaemon(t *testing.T) {
	useTempInstanceLock(t)
	first, previous, err := acquireInstance("/opt/prod/duckdb", 9495)
	if err != nil {
		t.Fatalf("acquireInstance failed: %v", err)
	}
	if previous != nil {
		t.Fatalf("previous = %+v, want nil on first acquire", previous)
	}
	defer first.release()

	if _, _, err := acquireInstance("/opt/prod/duckdb", 9495); err == nil || !strings.Contains(err.Error(), "拒绝启动第二个引擎") {
		t.Fatalf("第二个守护应被拒绝，得到: %v", err)
	}
	first.release()
	third, _, err := acquireInstance("/opt/prod/duckdb", 9495)
	if err != nil {
		t.Fatalf("释放后应可再次获取: %v", err)
	}
	third.release()
}

func TestAcquireInstanceReclaimsStaleState(t *testing.T) {
	useTempInstanceLock(t)
	stale := &instanceLock{dir: instanceLockPath("/opt/prod/duckdb", 9495)}
	if err := os.MkdirAll(stale.dir, 0700); err != nil {
		t.Fatal(err)
	}
	// 一个已不存在的属主与遗留引擎记录，模拟主进程被强杀。
	if err := stale.save(instanceState{OwnerPID: 2147483647, EnginePID: 2147483646, Port: 9495, CLI: "/opt/duckdb"}); err != nil {
		t.Fatal(err)
	}
	lock, previous, err := acquireInstance("/opt/prod/duckdb", 9495)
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

func TestParseEngineCmdline(t *testing.T) {
	cli := "/opt/plugins/lqs/bin/duckdb/v2.0.1/osx_arm64/duckdb"
	cmd := cli + " -cmd SET memory_limit='4GB'; LOAD quack; " +
		"CALL quack_serve('quack:127.0.0.1:9496', token => 'xxx');"
	p, ok := parseEngineCmdline(cmd, cli, 1234, 1234)
	if !ok || p.PID != 1234 || p.PGID != 1234 || p.Port != 9496 {
		t.Fatalf("parse = (%+v, %v), want pid/pgid=1234 port=9496", p, ok)
	}
	// 端口解析失败不影响身份判定，只是不做端口等待。
	p, ok = parseEngineCmdline(cli+" -cmd CALL quack_serve('quack:localhost');", cli, 7, 0)
	if !ok || p.PGID != 7 || p.Port != 0 {
		t.Fatalf("no-port parse = (%+v, %v), want pgid=7 port=0", p, ok)
	}
	for _, bad := range []string{
		"/other/duckdb -cmd CALL quack_serve('quack:127.0.0.1:9495');",
		cli + " -cmd SELECT 1;",
		"CALL quack_serve('quack:127.0.0.1:9495');",
	} {
		if _, ok := parseEngineCmdline(bad, cli, 1, 1); ok {
			t.Errorf("不应识别为遗留引擎: %s", bad)
		}
	}
}

// startFakeEngineProc 起一个自带进程组、命令行里带 CLI 路径与 quack_serve 的假遗留引擎。
func startFakeEngineProc(t *testing.T, cli string, port int) *exec.Cmd {
	t.Helper()
	// sh -c 的多余参数会进 $0/$1... 并出现在进程命令行里，正好模拟 CLI 路径与启动串；
	// 脚本里放两条命令，避免 shell 把单一命令 exec 掉导致 argv 丢失。
	cmd := exec.Command("sh", "-c", "sleep 30; true", cli,
		fmt.Sprintf("CALL quack_serve('quack:127.0.0.1:%d')", port))
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { terminateProcess(cmd); _ = cmd.Wait() })
	return cmd
}

func TestSweepOrphansKillsLeftover(t *testing.T) {
	useTempInstanceLock(t)
	cli := filepath.Join(t.TempDir(), "duckdb")
	cmd := startFakeEngineProc(t, cli, 19495)

	// 等进程枚举能看到它（ci 上 pgrep/proc 扫描有微小延迟）。
	seen := false
	for i := 0; i < 20; i++ {
		for _, p := range listEngineProcesses(cli) {
			if p.PID == cmd.Process.Pid {
				seen = true
			}
		}
		if seen {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !seen {
		t.Skip("本环境无法枚举进程命令行，跳过清扫验证（锁内状态兜底仍生效）")
	}

	var events []string
	sweepOrphans(context.Background(), Config{
		OnEvent: func(kind, _ string) { events = append(events, kind) },
	}, cli, 19495, 19495, nil)

	_ = cmd.Wait()
	if cmd.ProcessState == nil || cmd.ProcessState.Success() {
		t.Fatal("遗留引擎应被整组终止")
	}
	if len(events) == 0 || events[0] != "orphan_reclaimed" {
		t.Fatalf("events = %v, want [orphan_reclaimed]", events)
	}
}

func TestSweepOrphansIgnoresForeignEngine(t *testing.T) {
	useTempInstanceLock(t)
	cli := filepath.Join(t.TempDir(), "duckdb")
	foreign := filepath.Join(t.TempDir(), "other-duckdb")
	cmd := startFakeEngineProc(t, foreign, 19496)

	sweepOrphans(context.Background(), Config{}, cli, 19496, 19496, nil)
	if !processAlive(cmd.Process.Pid) {
		t.Fatal("不应终止 CLI 路径不匹配的 Quack 服务")
	}
}

// 同 CLI 但端口落在别的实例域时不得 kill：模拟同机生产/测试两套部署共用 CLI 路径。
func TestSweepOrphansIgnoresOtherPortDomain(t *testing.T) {
	useTempInstanceLock(t)
	cli := filepath.Join(t.TempDir(), "duckdb")
	cmd := startFakeEngineProc(t, cli, 19595)

	seen := false
	for i := 0; i < 20; i++ {
		for _, p := range listEngineProcesses(cli) {
			if p.PID == cmd.Process.Pid {
				seen = true
			}
		}
		if seen {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !seen {
		t.Skip("本环境无法枚举进程命令行，跳过区间隔离验证")
	}

	sweepOrphans(context.Background(), Config{}, cli, 19495, 19495, nil)
	if !processAlive(cmd.Process.Pid) {
		t.Fatal("端口区间外的同 CLI 实例不应被 kill")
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
