// Command fetch-extensions 按 DuckDB 版本/平台从官方仓库下载预编译扩展，产出离线目录。
//
// 本工具是纯 Go 下载器：不链接 DuckDB 引擎、不需要 CGO。版本号由 -version 显式传入
// （与 fetch-cli 的 DUCKDB_VERSION_DIR 一致），扩展是否可 LOAD 由目标机上的 CLI 在启动时验证，
// 下载阶段只做 HTTP 获取与落盘，不打开数据库。
package main

import (
	"archive/tar"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

type knownExtension struct {
	file string
	url  func(version, platform string) string
}

var knownExtensions = map[string]knownExtension{
	"mysql":            {file: "mysql_scanner", url: coreURL("mysql_scanner")},
	"postgres_scanner": {file: "postgres_scanner", url: coreURL("postgres_scanner")},
	"excel":            {file: "excel", url: coreURL("excel")},
	"quack":            {file: "quack", url: coreURL("quack")},
	"httpfs":           {file: "httpfs", url: coreURL("httpfs")},
	"odbc":             {file: "odbc_scanner", url: coreURL("odbc_scanner")},
}

func coreURL(name string) func(version, platform string) string {
	return func(version, platform string) string {
		return fmt.Sprintf("https://extensions.duckdb.org/%s/%s/%s.duckdb_extension.gz", version, platform, name)
	}
}

func main() {
	target := flag.String("dir", "extensions", "extension root directory")
	list := flag.String("extensions", "quack,httpfs,excel", "comma-separated built-in extension names")
	platform := flag.String("platform", hostPlatform(), "target platform, e.g. linux_amd64, linux_arm64, osx_arm64")
	version := flag.String("version", "", "DuckDB version directory, e.g. v2.0.1 (required)")
	odbcURL := flag.String("odbc-url", "", "override the ODBC extension download URL")
	bundle := flag.String("bundle", "", "optional .tar.gz output containing the version/platform tree")
	flag.Parse()

	if strings.TrimSpace(*version) == "" {
		log.Fatal("-version 不能为空，请传入与 CLI 一致的 DuckDB 版本目录（如 v2.0.1）")
	}
	if !validVersion(*version) {
		log.Fatalf("版本号不合法：%q（应形如 v2.0.1）", *version)
	}
	if err := validatePlatform(*platform); err != nil {
		log.Fatal(err)
	}
	absolute, err := filepath.Abs(*target)
	if err != nil {
		log.Fatalf("resolve extension dir: %v", err)
	}
	if err := os.MkdirAll(absolute, 0o755); err != nil {
		log.Fatalf("create extension dir: %v", err)
	}

	fmt.Printf("duckdb %s, target platform %s\n", *version, *platform)

	downloaded := 0
	for _, raw := range strings.Split(*list, ",") {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		extension, ok := knownExtensions[name]
		if !ok {
			log.Fatalf("未知内置扩展 %q；可用：%s", name, strings.Join(sortedKnownExtensions(), ", "))
		}
		url := extension.url(*version, *platform)
		if name == "odbc" && *odbcURL != "" {
			url = *odbcURL
		}
		dest := filepath.Join(absolute, *version, *platform, extension.file+".duckdb_extension")
		if err := downloadToFile(url, dest); err != nil {
			log.Fatalf("download %s: %v", name, err)
		}
		downloaded++
		fmt.Printf("downloaded %-16s -> %s\n", name, dest)
	}
	if downloaded == 0 {
		log.Fatal("-extensions 至少指定一个内置扩展")
	}

	fmt.Printf("extension directory: %s\n", absolute)
	if *bundle != "" {
		bundlePath, err := filepath.Abs(*bundle)
		if err != nil {
			log.Fatalf("resolve bundle path: %v", err)
		}
		if err := writeBundle(absolute, bundlePath); err != nil {
			log.Fatalf("write bundle: %v", err)
		}
		fmt.Printf("extension bundle: %s\n", bundlePath)
	}
}

func validVersion(value string) bool {
	if !strings.HasPrefix(value, "v") || len(value) < 4 {
		return false
	}
	for _, r := range value[1:] {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

func sortedKnownExtensions() []string {
	names := make([]string, 0, len(knownExtensions))
	for name := range knownExtensions {
		names = append(names, name)
	}
	return names
}

func downloadToFile(url, dest string) error {
	response, err := http.Get(url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, response.Status)
	}

	var reader io.Reader = response.Body
	if strings.HasSuffix(strings.SplitN(url, "?", 2)[0], ".gz") {
		compressed, err := gzip.NewReader(response.Body)
		if err != nil {
			return fmt.Errorf("decompress: %w", err)
		}
		defer compressed.Close()
		reader = compressed
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	temporary := dest + ".tmp"
	file, err := os.Create(temporary)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, reader); err != nil {
		file.Close()
		_ = os.Remove(temporary)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return os.Rename(temporary, dest)
}

func writeBundle(root, dest string) error {
	relative, err := filepath.Rel(root, dest)
	if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("bundle output must be outside %s", root)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}

	file, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed := gzip.NewWriter(file)
	defer compressed.Close()
	archive := tar.NewWriter(compressed)
	defer archive.Close()

	return filepath.Walk(root, func(current string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, current)
		if err != nil || relative == "." {
			return err
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(relative)
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		source, err := os.Open(current)
		if err != nil {
			return err
		}
		defer source.Close()
		_, err = io.Copy(archive, source)
		return err
	})
}

func hostPlatform() string {
	osName := runtime.GOOS
	if osName == "darwin" {
		osName = "osx"
	}
	return osName + "_" + runtime.GOARCH
}

func validatePlatform(platform string) error {
	switch platform {
	case "osx_amd64", "osx_arm64", "linux_amd64", "linux_arm64",
		"linux_amd64_musl", "linux_arm64_musl", "windows_amd64":
		return nil
	default:
		return fmt.Errorf("unsupported platform %q", platform)
	}
}

func nameFromURL(value string) string {
	base := path.Base(strings.SplitN(value, "?", 2)[0])
	base = strings.TrimSuffix(base, ".gz")
	base = strings.TrimSuffix(base, ".duckdb_extension")
	return base
}
