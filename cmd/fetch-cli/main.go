// Command fetch-cli 下载官方 DuckDB CLI，放到 dist/bin/duckdb/v<version>/<platform>/duckdb。
//
// 与 cmd/fetch-extensions 同一套平台命名（osx_arm64 / linux_amd64 等），
// 产物落在被 .gitignore 忽略的 dist/ 下，按版本和平台分组，只做交付打包，不进版本库。
// CLI 是独立分析进程，不链接进 Go 程序；Go 侧仍可 CGO_ENABLED=0。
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
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const defaultVersion = "2.0.1"

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func main() {
	platform := flag.String("platform", hostPlatform(), "target platform, e.g. osx_arm64, linux_amd64, linux_amd64_musl")
	version := flag.String("version", defaultVersion, "DuckDB release version")
	dir := flag.String("dir", "dist", "output root; binary goes to <dir>/bin/duckdb/v<version>/<platform>/duckdb")
	loaderFrom := flag.String("loader-from", "", "local musl dynamic loader to bundle (musl platforms only)")
	flag.Parse()

	if *loaderFrom != "" && loaderName(*platform) == "" {
		log.Fatalf("-loader-from 只适用于 musl 平台，当前为 %q", *platform)
	}

	if err := validatePlatform(*platform); err != nil {
		log.Fatal(err)
	}
	releaseVersion := strings.TrimPrefix(strings.TrimSpace(*version), "v")
	if !versionPattern.MatchString(releaseVersion) {
		log.Fatalf("版本号格式不正确：%q", *version)
	}
	versionDir := "v" + releaseVersion
	asset := cliAsset(*platform)
	downloadURL := fmt.Sprintf("https://github.com/duckdb/duckdb/releases/download/v%s/%s", releaseVersion, asset)

	root, err := filepath.Abs(*dir)
	if err != nil {
		log.Fatalf("resolve output dir: %v", err)
	}
	destDir := filepath.Join(root, "bin", "duckdb", versionDir, *platform)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		log.Fatalf("create %s: %v", destDir, err)
	}

	client := &http.Client{Timeout: 5 * time.Minute}
	response, err := client.Get(downloadURL)
	if err != nil {
		log.Fatalf("GET %s: %v", downloadURL, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		log.Fatalf("GET %s: %s", downloadURL, response.Status)
	}

	compressed, err := gzip.NewReader(response.Body)
	if err != nil {
		log.Fatalf("读取 gzip: %v", err)
	}
	defer compressed.Close()

	wanted := "duckdb"
	if strings.HasPrefix(*platform, "windows_") {
		wanted = "duckdb.exe"
	}
	reader := tar.NewReader(compressed)
	found := false
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			log.Fatalf("解压 tar: %v", err)
		}
		if filepath.Base(header.Name) != wanted || header.Typeflag != tar.TypeReg {
			continue
		}
		temporary, err := os.CreateTemp(destDir, ".duckdb-cli-*")
		if err != nil {
			log.Fatalf("创建临时文件: %v", err)
		}
		temporaryName := temporary.Name()
		cleanup := func() { _ = os.Remove(temporaryName) }
		if _, err := io.Copy(temporary, reader); err != nil {
			temporary.Close()
			cleanup()
			log.Fatalf("写入 CLI: %v", err)
		}
		if err := temporary.Close(); err != nil {
			cleanup()
			log.Fatalf("关闭临时文件: %v", err)
		}
		if err := os.Chmod(temporaryName, 0o755); err != nil {
			cleanup()
			log.Fatalf("设置可执行权限: %v", err)
		}
		dest := filepath.Join(destDir, wanted)
		if err := os.Rename(temporaryName, dest); err != nil {
			cleanup()
			log.Fatalf("替换 %s: %v", dest, err)
		}
		found = true
		break
	}
	if !found {
		log.Fatalf("压缩包 %s 中没有 %s", asset, wanted)
	}
	fmt.Printf("duckdb CLI v%s (%s): %s\n", releaseVersion, *platform, filepath.Join(destDir, wanted))

	loader := loaderName(*platform)
	if loader == "" {
		return
	}
	loaderPath := filepath.Join(destDir, loader)
	if *loaderFrom != "" {
		if err := copyLoader(*loaderFrom, loaderPath); err != nil {
			log.Fatalf("复制 musl 加载器: %v", err)
		}
		fmt.Printf("musl loader: %s\n", loaderPath)
		return
	}
	fmt.Printf("提示：%s 的 CLI 需要 musl 动态加载器；目标机若未装 musl libc，请加 -loader-from <ld-musl-*.so.1> 随包携带\n", *platform)
}

func cliAsset(platform string) string {
	return "duckdb-cli-" + strings.ReplaceAll(platform, "_", "-") + ".tar.gz"
}

// loaderName 返回 musl 平台动态加载器的文件名；非 musl 平台返回空串。
func loaderName(platform string) string {
	switch platform {
	case "linux_amd64_musl":
		return "ld-musl-x86_64.so.1"
	case "linux_arm64_musl":
		return "ld-musl-aarch64.so.1"
	default:
		return ""
	}
}

func copyLoader(source, dest string) error {
	payload, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("读取 %s: %w", source, err)
	}
	if len(payload) == 0 {
		return fmt.Errorf("加载器文件为空: %s", source)
	}
	if err := os.WriteFile(dest, payload, 0o755); err != nil {
		return fmt.Errorf("写出 %s: %w", dest, err)
	}
	return nil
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
		"linux_amd64_musl", "linux_arm64_musl", "windows_amd64", "windows_arm64":
		return nil
	default:
		return fmt.Errorf("unsupported platform %q", platform)
	}
}
