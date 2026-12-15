package bundle

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tarEntry 是测试用 tarball 的一个条目。
type tarEntry struct {
	name string
	body string
	mode int64
	dir  bool
}

// writeTarGz 构造测试用平台包。
func writeTarGz(t *testing.T, path string, entries []tarEntry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body))}
		if e.dir {
			hdr.Typeflag = tar.TypeDir
			hdr.Size = 0
		} else {
			hdr.Typeflag = tar.TypeReg
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if !e.dir {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

// bundleEntries 构造一个最小合法平台包内容（lqs.env + 假 CLI）。
func bundleEntries(version, platform string) []tarEntry {
	cliRel := "bin/duckdb/" + version + "/" + platform + "/duckdb"
	env := "LQS_PLATFORM=" + platform + "\n" +
		"LQS_DUCKDB_VERSION=" + version + "\n" +
		"LQS_CLI=" + cliRel + "\n" +
		"LQS_EXT_DIR=extensions/duckdb\n"
	return []tarEntry{
		{name: "lqs.env", body: env, mode: 0644},
		{name: cliRel, body: "#!/bin/sh\n", mode: 0644}, // 故意不带可执行位，验证恢复
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	writeTarGz(t, filepath.Join(dir, "duckdb-cli-v2.0.1-linux_amd64_musl.tar.gz"), bundleEntries("v2.0.1", "linux_amd64_musl"))
	writeTarGz(t, filepath.Join(dir, "duckdb-cli-v2.0.1-osx_arm64.tar.gz"), bundleEntries("v2.0.1", "osx_arm64"))
	// 不符合命名的文件应被忽略
	if err := os.WriteFile(filepath.Join(dir, "README.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "duckdb-cli-v9.9.9-linux_amd64.tar.gz"), 0755); err != nil {
		t.Fatal(err) // 同名目录不算候选
	}

	got, err := Find([]string{dir, filepath.Join(dir, "not-exist")})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("候选数 = %d, want 2", len(got))
	}
	for _, b := range got {
		if b.Version != "v2.0.1" {
			t.Errorf("Version = %q", b.Version)
		}
		if !filepath.IsAbs(b.Path) {
			t.Errorf("Path 应为绝对路径: %q", b.Path)
		}
	}
}

func TestSelectForHost(t *testing.T) {
	cands := []Bundle{
		{Path: "a", Version: "v2.0.1", Platform: "linux_amd64"},
		{Path: "b", Version: "v2.0.1", Platform: "linux_amd64_musl"},
		{Path: "c", Version: "v2.0.1", Platform: "osx_arm64"},
		{Path: "d", Version: "v2.1.0", Platform: "linux_amd64_musl"},
	}
	if got := SelectForHost(cands, "linux", "amd64"); got == nil || got.Path != "d" {
		t.Errorf("linux 应优先 musl 且取最高版本, got %+v", got)
	}
	noMusl := cands[:1]
	if got := SelectForHost(noMusl, "linux", "amd64"); got == nil || got.Path != "a" {
		t.Errorf("无 musl 时应回退原生 linux 包, got %+v", got)
	}
	if got := SelectForHost(cands, "darwin", "arm64"); got == nil || got.Path != "c" {
		t.Errorf("darwin 应选 osx_arm64, got %+v", got)
	}
	if got := SelectForHost(cands, "windows", "amd64"); got != nil {
		t.Errorf("windows 不应命中, got %+v", got)
	}
	if got := SelectForHost(cands, "linux", "arm64"); got != nil {
		t.Errorf("架构不匹配不应命中, got %+v", got)
	}
}

func TestEnsureExtractedAndIdempotent(t *testing.T) {
	src := t.TempDir()
	tarball := filepath.Join(src, "duckdb-cli-v2.0.1-linux_amd64_musl.tar.gz")
	writeTarGz(t, tarball, bundleEntries("v2.0.1", "linux_amd64_musl"))
	b := Bundle{Path: tarball, Version: "v2.0.1", Platform: "linux_amd64_musl"}
	extractDir := filepath.Join(src, "runtime")

	envPath, err := EnsureExtracted(b, extractDir)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(extractDir, "v2.0.1-linux_amd64_musl", "lqs.env")
	if envPath != want {
		t.Fatalf("envPath = %q, want %q", envPath, want)
	}
	// 可执行位应被恢复
	cli := filepath.Join(extractDir, "v2.0.1-linux_amd64_musl", "bin/duckdb/v2.0.1/linux_amd64_musl/duckdb")
	info, err := os.Stat(cli)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0111 == 0 {
		t.Errorf("CLI 可执行位未恢复: %v", info.Mode())
	}

	// 幂等：放一个标记文件，二次解压不应重建目录
	marker := filepath.Join(filepath.Dir(envPath), "marker.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureExtracted(b, extractDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("幂等复用失败，目录被重建: %v", err)
	}
}

func TestEnsureExtractedVersionMismatchReextracts(t *testing.T) {
	src := t.TempDir()
	extractDir := filepath.Join(src, "runtime")
	// 预置一个旧版本目录
	old := filepath.Join(extractDir, "v2.0.1-linux_amd64_musl")
	if err := os.MkdirAll(old, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "lqs.env"), []byte("LQS_DUCKDB_VERSION=v1.9.0\n"), 0644); err != nil {
		t.Fatal(err)
	}

	tarball := filepath.Join(src, "duckdb-cli-v2.0.1-linux_amd64_musl.tar.gz")
	writeTarGz(t, tarball, bundleEntries("v2.0.1", "linux_amd64_musl"))
	envPath, err := EnsureExtracted(Bundle{Path: tarball, Version: "v2.0.1", Platform: "linux_amd64_musl"}, extractDir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "LQS_DUCKDB_VERSION=v2.0.1") {
		t.Errorf("版本不一致时应重新解压, got %s", data)
	}
}

func TestExtractRejectsTarSlip(t *testing.T) {
	for _, name := range []string{"../evil.sh", "/etc/evil.sh", "a/../../evil.sh"} {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			tarball := filepath.Join(src, "duckdb-cli-v2.0.1-linux_amd64.tar.gz")
			entries := append(bundleEntries("v2.0.1", "linux_amd64"), tarEntry{name: name, body: "evil", mode: 0644})
			writeTarGz(t, tarball, entries)
			_, err := EnsureExtracted(Bundle{Path: tarball, Version: "v2.0.1", Platform: "linux_amd64"}, filepath.Join(src, "runtime"))
			if err == nil {
				t.Fatalf("应拒绝越界条目 %q", name)
			}
			// 越界文件不得落盘
			if _, statErr := os.Stat(filepath.Join(src, "evil.sh")); statErr == nil {
				t.Errorf("越界文件落盘了: %s", name)
			}
		})
	}
}

func TestExtractCorruptedBundle(t *testing.T) {
	src := t.TempDir()
	tarball := filepath.Join(src, "duckdb-cli-v2.0.1-linux_amd64.tar.gz")
	if err := os.WriteFile(tarball, []byte("not a gzip"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := EnsureExtracted(Bundle{Path: tarball, Version: "v2.0.1", Platform: "linux_amd64"}, filepath.Join(src, "runtime"))
	if err == nil {
		t.Fatal("损坏包应报错")
	}
	// 失败后不留临时目录
	entries, _ := os.ReadDir(filepath.Join(src, "runtime"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".extract-") {
			t.Errorf("临时目录未清理: %s", e.Name())
		}
	}
}

func TestExtractMissingManifest(t *testing.T) {
	src := t.TempDir()
	tarball := filepath.Join(src, "duckdb-cli-v2.0.1-linux_amd64.tar.gz")
	writeTarGz(t, tarball, []tarEntry{{name: "bin/duckdb/v2.0.1/linux_amd64/duckdb", body: "x", mode: 0755}})
	_, err := EnsureExtracted(Bundle{Path: tarball, Version: "v2.0.1", Platform: "linux_amd64"}, filepath.Join(src, "runtime"))
	if err == nil || !strings.Contains(err.Error(), "lqs.env") {
		t.Fatalf("缺少 lqs.env 应报错, got %v", err)
	}
}
