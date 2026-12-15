package engine

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// clearEngineEnv 清掉可能影响引擎解析的环境变量，保证测试可控。
func clearEngineEnv(t *testing.T) {
	t.Helper()
	t.Setenv("LQS_DUCKDB_BIN", "")
	t.Setenv("LQS_ENV_FILE", "")
	t.Setenv("PATH", "")
}

func TestStartNoEngineReturnsNil(t *testing.T) {
	clearEngineEnv(t)
	h, err := Start(context.Background(), Options{})
	if err != nil {
		t.Fatalf("无引擎时应返回 (nil, nil)，got err=%v", err)
	}
	if h != nil {
		t.Fatalf("无引擎时应返回 nil 句柄，got %+v", h)
	}
}

func TestStartExplicitBinStoppedOnCanceledCtx(t *testing.T) {
	clearEngineEnv(t)
	bin := filepath.Join(t.TempDir(), "fake-duckdb")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LQS_DUCKDB_BIN", bin)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 已取消：守护循环立即退出，不真正拉起进程
	h, err := Start(ctx, Options{})
	if err != nil || h == nil {
		t.Fatalf("Start = (%v, %v), want 句柄", h, err)
	}
	if h.CLIPath() != bin {
		t.Errorf("CLIPath = %q, want %q", h.CLIPath(), bin)
	}
	if h.Token() != DefaultToken {
		t.Errorf("Token = %q, want 默认 token", h.Token())
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if h.Status().State == StateStopped {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("ctx 取消后状态应为 stopped，got %+v", h.Status())
}

// hostPlatform 返回当前平台对应的包平台名（linux 取 musl 变体）。
func hostPlatform() string {
	if runtime.GOOS == "darwin" {
		return "osx_" + runtime.GOARCH
	}
	return "linux_" + runtime.GOARCH + "_musl"
}

// writeBundleTarball 构造最小合法平台包。
func writeBundleTarball(t *testing.T, dir, version, platform string) string {
	t.Helper()
	path := filepath.Join(dir, "duckdb-cli-"+version+"-"+platform+".tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	cliRel := "bin/duckdb/" + version + "/" + platform + "/duckdb"
	entries := []struct{ name, body string }{
		{"lqs.env", "LQS_PLATFORM=" + platform + "\nLQS_DUCKDB_VERSION=" + version + "\nLQS_CLI=" + cliRel + "\nLQS_EXT_DIR=extensions/duckdb\n"},
		{cliRel, "#!/bin/sh\n"},
	}
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0644, Size: int64(len(e.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStartExtractsBundle(t *testing.T) {
	clearEngineEnv(t)
	root := t.TempDir()
	analysis := filepath.Join(root, "analysis")
	if err := os.MkdirAll(analysis, 0755); err != nil {
		t.Fatal(err)
	}
	platform := hostPlatform()
	writeBundleTarball(t, analysis, "v2.0.1", platform)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h, err := Start(ctx, Options{BundleDirs: []string{analysis}})
	if err != nil || h == nil {
		t.Fatalf("Start = (%v, %v), want 句柄", h, err)
	}
	// 缺省解压到第一个搜索目录下的 runtime/
	wantPrefix := filepath.Join(analysis, "runtime", "v2.0.1-"+platform)
	if !strings.HasPrefix(h.CLIPath(), wantPrefix) {
		t.Errorf("CLIPath = %q, want 前缀 %q", h.CLIPath(), wantPrefix)
	}
	if _, err := os.Stat(filepath.Join(wantPrefix, "lqs.env")); err != nil {
		t.Errorf("lqs.env 未解压就位: %v", err)
	}
}

func TestStartCorruptedBundleReturnsError(t *testing.T) {
	clearEngineEnv(t)
	root := t.TempDir()
	analysis := filepath.Join(root, "analysis")
	if err := os.MkdirAll(analysis, 0755); err != nil {
		t.Fatal(err)
	}
	name := "duckdb-cli-v2.0.1-" + hostPlatform() + ".tar.gz"
	if err := os.WriteFile(filepath.Join(analysis, name), []byte("broken"), 0644); err != nil {
		t.Fatal(err)
	}
	h, err := Start(context.Background(), Options{BundleDirs: []string{analysis}})
	if err == nil {
		t.Fatal("损坏包应报错")
	}
	if h != nil {
		t.Errorf("报错时不应返回句柄")
	}
}

func TestResolveToken(t *testing.T) {
	t.Setenv("LQS_QUACK_TOKEN", "")
	if got := resolveToken(""); got != DefaultToken {
		t.Errorf("空配置应回退默认, got %q", got)
	}
	if got := resolveToken("explicit"); got != "explicit" {
		t.Errorf("显式配置优先, got %q", got)
	}
	t.Setenv("LQS_QUACK_TOKEN", "from-env")
	if got := resolveToken(""); got != "from-env" {
		t.Errorf("应回退环境变量, got %q", got)
	}
	if got := resolveToken("explicit"); got != "explicit" {
		t.Errorf("显式配置应优先于环境变量, got %q", got)
	}
}
