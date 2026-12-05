// Command fetch-cli 下载官方 DuckDB CLI，放到 dist/bin/duckdb/v<version>/<platform>/duckdb。
//
// 与 cmd/fetch-extensions 同一套平台命名（osx_arm64 / linux_amd64 等），
// 产物落在被 .gitignore 忽略的 dist/ 下，按版本和平台分组，只做交付打包，不进版本库。
// CLI 是独立分析进程，不链接进 Go 程序；Go 侧仍可 CGO_ENABLED=0。
package main

import (
	"archive/tar"
	"bytes"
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
	"sort"
	"strings"
	"time"
)

const (
	defaultVersion = "2.0.1"
	// musl 动态加载器不在 DuckDB 官方压缩包里，从 Alpine 官方 musl 包提取。
	// 分支固定、具体版本号从仓库索引解析，避免写死一个会失效的 apk 文件名。
	alpineBranch   = "v3.20"
	alpineIndexURL = "https://dl-cdn.alpinelinux.org/alpine/" + alpineBranch + "/main/%s/"
	// 微软只发布带 EULA 的专有 ODBC 驱动；产物只在构建期落到 dist/，不进版本库。
	msodbcDriverURL  = "https://download.microsoft.com/download/0b3d5518-b4a7-4a2b-afc7-7ee9e967f93c/msodbcsql18_18.6.2.1-1_%s.apk"
	msodbcDriverLib  = "libmsodbcsql-18.6.so.2.1"
	msodbcDriverName = "ODBC Driver 18 for SQL Server"
)

var (
	versionPattern      = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	muslAPKPattern      = regexp.MustCompile(`musl-[0-9][0-9A-Za-z._+-]*\.apk`)
	libstdcxxAPKPattern = regexp.MustCompile(`libstdc\+\+-[0-9][0-9A-Za-z._+-]*\.apk`)
	libgccAPKPattern    = regexp.MustCompile(`libgcc-[0-9][0-9A-Za-z._+-]*\.apk`)
	unixodbcAPKPattern  = regexp.MustCompile(`unixodbc-[0-9][0-9A-Za-z._+-]*\.apk`)
	krb5APKPattern      = regexp.MustCompile(`krb5-libs-[0-9][0-9A-Za-z._+-]*\.apk`)
	keyutilsAPKPattern  = regexp.MustCompile(`keyutils-libs-[0-9][0-9A-Za-z._+-]*\.apk`)
	comErrAPKPattern    = regexp.MustCompile(`libcom_err-[0-9][0-9A-Za-z._+-]*\.apk`)
)

type apkAsset struct {
	source     *regexp.Regexp
	dest       string
	permission os.FileMode
}

type apkBundle struct {
	label   string
	pattern *regexp.Regexp
	dest    string
	assets  []apkAsset
}

// muslBundleSpecs 描述随包携带的 musl C++/ODBC 运行时。
// 文件名用正则匹配而不写死版本号；目标名统一用 SONAME，便于 LD_LIBRARY_PATH 解析。
func muslBundleSpecs(runtimeDir string) []apkBundle {
	return []apkBundle{
		{
			label: "libstdc++", pattern: libstdcxxAPKPattern, dest: runtimeDir,
			assets: []apkAsset{{regexp.MustCompile(`^libstdc\+\+\.so\.6\.[0-9].*$`), "libstdc++.so.6", 0o644}},
		},
		{
			label: "libgcc", pattern: libgccAPKPattern, dest: runtimeDir,
			assets: []apkAsset{{regexp.MustCompile(`^libgcc_s\.so\.1$`), "libgcc_s.so.1", 0o644}},
		},
		{
			label: "unixodbc", pattern: unixodbcAPKPattern, dest: runtimeDir,
			assets: []apkAsset{
				{regexp.MustCompile(`^libodbc\.so\.2\.[0-9].*$`), "libodbc.so.2", 0o644},
				{regexp.MustCompile(`^libodbcinst\.so\.2\.[0-9].*$`), "libodbcinst.so.2", 0o644},
			},
		},
		{
			label: "krb5-libs", pattern: krb5APKPattern, dest: runtimeDir,
			assets: []apkAsset{
				{regexp.MustCompile(`^libkrb5\.so\.3\.[0-9].*$`), "libkrb5.so.3", 0o644},
				{regexp.MustCompile(`^libgssapi_krb5\.so\.2\.[0-9].*$`), "libgssapi_krb5.so.2", 0o644},
				{regexp.MustCompile(`^libkrb5support\.so\.0\.[0-9].*$`), "libkrb5support.so.0", 0o644},
				{regexp.MustCompile(`^libk5crypto\.so\.3\.[0-9].*$`), "libk5crypto.so.3", 0o644},
			},
		},
		{
			label: "keyutils-libs", pattern: keyutilsAPKPattern, dest: runtimeDir,
			assets: []apkAsset{{regexp.MustCompile(`^libkeyutils\.so\.1\.[0-9].*$`), "libkeyutils.so.1", 0o644}},
		},
		{
			label: "libcom_err", pattern: comErrAPKPattern, dest: runtimeDir,
			assets: []apkAsset{{regexp.MustCompile(`^libcom_err\.so\.2\.[0-9].*$`), "libcom_err.so.2", 0o644}},
		},
	}
}

func main() {
	platform := flag.String("platform", hostPlatform(), "target platform, e.g. osx_arm64, linux_amd64, linux_amd64_musl")
	version := flag.String("version", defaultVersion, "DuckDB release version")
	dir := flag.String("dir", "dist", "output root; binary goes to <dir>/bin/duckdb/v<version>/<platform>/duckdb")
	loaderFrom := flag.String("loader-from", "", "local musl dynamic loader to bundle (musl platforms only)")
	odbcDriverURL := flag.String("odbc-driver-url", "", "override the Microsoft ODBC driver apk URL (musl platforms only)")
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
	} else if info, err := os.Stat(loaderPath); err == nil && info.Size() > 0 {
		fmt.Printf("musl loader 已缓存: %s\n", loaderPath)
	} else {
		apkURL, err := muslLoaderURL(client, *platform)
		if err != nil {
			log.Fatalf("解析 musl 加载器下载地址: %v", err)
		}
		if err := extractLoader(client, apkURL, loaderPath, loader); err != nil {
			log.Fatalf("下载 musl 加载器: %v（也可显式指定 -loader-from）", err)
		}
		fmt.Printf("musl loader (Alpine %s): %s\n", alpineBranch, loaderPath)
	}

	if err := fetchMuslRuntime(client, root, versionDir, *platform, *odbcDriverURL); err != nil {
		log.Fatalf("下载 musl 运行时与 ODBC 驱动: %v", err)
	}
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

// alpineArch 把 Lqs 平台名映射到 Alpine 官方仓库的架构目录。
func alpineArch(platform string) string {
	switch platform {
	case "linux_amd64_musl":
		return "x86_64"
	case "linux_arm64_musl":
		return "aarch64"
	default:
		return ""
	}
}

// msodbcArch 把 Lqs 平台名映射到微软驱动包的架构名。
func msodbcArch(platform string) string {
	switch platform {
	case "linux_amd64_musl":
		return "amd64"
	case "linux_arm64_musl":
		return "arm64"
	default:
		return ""
	}
}

// muslLoaderURL 从 Alpine 仓库索引里解析当前 musl 包的地址，不写死易失效的版本号。
func muslLoaderURL(client *http.Client, platform string) (string, error) {
	return alpinePackageURL(client, platform, muslAPKPattern, "musl")
}

// alpinePackageURL 从固定分支的 Alpine 索引里解析包名，避免写死会失效的版本号。
func alpinePackageURL(client *http.Client, platform string, pattern *regexp.Regexp, label string) (string, error) {
	arch := alpineArch(platform)
	if arch == "" {
		return "", fmt.Errorf("平台 %q 不需要 musl 运行时", platform)
	}
	index := fmt.Sprintf(alpineIndexURL, arch)
	response, err := client.Get(index)
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", index, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", index, response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return "", fmt.Errorf("读取索引: %w", err)
	}
	names := make(map[string]struct{})
	for _, match := range pattern.FindAllString(string(body), -1) {
		names[match] = struct{}{}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("索引 %s 中没有 %s 包", index, label)
	}
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(list)))
	for _, name := range list {
		url := index + name
		request, err := http.NewRequest(http.MethodHead, url, nil)
		if err != nil {
			return "", fmt.Errorf("构造 HEAD %s: %w", url, err)
		}
		response, err := client.Do(request)
		if err != nil {
			return "", fmt.Errorf("HEAD %s: %w", url, err)
		}
		response.Body.Close()
		if response.StatusCode == http.StatusOK {
			return url, nil
		}
	}
	return "", fmt.Errorf("索引 %s 中没有可用的 %s 包", index, label)
}

// extractLoader 从 Alpine apk（一段或多段 gzip tar）里取出加载器并写到固定目标路径。
func extractLoader(client *http.Client, apkURL, dest, loader string) error {
	response, err := client.Get(apkURL)
	if err != nil {
		return fmt.Errorf("GET %s: %w", apkURL, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", apkURL, response.Status)
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("读取 apk: %w", err)
	}

	for offset := 0; offset < len(payload); {
		source := bytes.NewReader(payload[offset:])
		compressed, err := gzip.NewReader(source)
		if err != nil {
			return fmt.Errorf("读取 gzip 段: %w", err)
		}
		compressed.Multistream(false)
		reader := tar.NewReader(compressed)
		for {
			header, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("解压 tar: %w", err)
			}
			// 只按文件名匹配，绝不用归档里的路径拼目标路径。
			if header.Typeflag != tar.TypeReg || filepath.Base(header.Name) != loader {
				continue
			}
			file, err := io.ReadAll(io.LimitReader(reader, 16<<20))
			if err != nil {
				return fmt.Errorf("读取 %s: %w", loader, err)
			}
			if len(file) == 0 {
				return fmt.Errorf("加载器文件为空: %s", loader)
			}
			if err := os.WriteFile(dest, file, 0o755); err != nil {
				return fmt.Errorf("写出 %s: %w", dest, err)
			}
			return nil
		}
		consumed := len(payload) - offset - source.Len()
		if consumed <= 0 {
			break
		}
		offset += consumed
	}
	return fmt.Errorf("Alpine 包 %s 中没有 %s", apkURL, loader)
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

// fetchMuslRuntime 把 musl 版 C++ 运行时与 SQL Server ODBC 驱动写进 dist/lib，
// 这些专有/第三方产物只在构建机下载，不进版本库。
func fetchMuslRuntime(client *http.Client, root, versionDir, platform, driverURLOverride string) error {
	arch := alpineArch(platform)
	if arch == "" {
		return nil
	}
	runtimeDir := filepath.Join(root, "lib", "duckdb", versionDir, platform)
	licenseDir := filepath.Join(root, "licenses")
	etcDir := filepath.Join(root, "etc")
	for _, dir := range []string{runtimeDir, licenseDir, etcDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建 %s: %w", dir, err)
		}
	}

	for _, bundle := range muslBundleSpecs(runtimeDir) {
		if assetsCached(bundle.dest, bundle.assets) {
			continue
		}
		apkURL, err := alpinePackageURL(client, platform, bundle.pattern, bundle.label)
		if err != nil {
			return err
		}
		if err := extractApkAssets(client, apkURL, bundle.assets, bundle.dest); err != nil {
			return fmt.Errorf("解析 %s: %w", bundle.label, err)
		}
		fmt.Printf("musl runtime (%s): %s\n", bundle.label, bundle.dest)
	}

	driverURL := driverURLOverride
	if driverURL == "" {
		driverURL = fmt.Sprintf(msodbcDriverURL, msodbcArch(platform))
	}
	if !strings.HasPrefix(driverURL, "https://") {
		return fmt.Errorf("ODBC 驱动地址必须是 https: %q", driverURL)
	}
	driverAssets := []apkAsset{
		{regexp.MustCompile(`^libmsodbcsql-[0-9].*\.so\.[0-9.]+$`), msodbcDriverLib, 0o644},
	}
	if !assetsCached(runtimeDir, driverAssets) {
		if err := extractApkAssets(client, driverURL, driverAssets, runtimeDir); err != nil {
			return fmt.Errorf("解析 Microsoft ODBC 驱动: %w", err)
		}
	}
	licenseAsset := []apkAsset{{regexp.MustCompile(`^LICENSE\.txt$`), "msodbcsql18-LICENSE.txt", 0o644}}
	if !assetsCached(licenseDir, licenseAsset) {
		if err := extractApkAssets(client, driverURL, licenseAsset, licenseDir); err != nil {
			return fmt.Errorf("解析 Microsoft ODBC 驱动许可证: %w", err)
		}
	}

	odbcinst := fmt.Sprintf("[%s]\nDescription=%s\nDriver=%s\n", msodbcDriverName, msodbcDriverName, msodbcDriverLib)
	if err := os.WriteFile(filepath.Join(etcDir, "odbcinst.ini"), []byte(odbcinst), 0o644); err != nil {
		return fmt.Errorf("写出 odbcinst.ini: %w", err)
	}
	notice := "随包第三方组件：Alpine Linux musl / libstdc++ / libgcc / unixODBC / krb5 / keyutils / libcom_err，" +
		"以及 Microsoft ODBC Driver 18 for SQL Server。微软驱动为专有软件，许可证见 licenses/msodbcsql18-LICENSE.txt，" +
		"构建期从 Microsoft 官方地址下载，不随仓库分发二进制。\n"
	if err := os.WriteFile(filepath.Join(licenseDir, "THIRD_PARTY_NOTICES.txt"), []byte(notice), 0o644); err != nil {
		return fmt.Errorf("写出第三方声明: %w", err)
	}
	fmt.Printf("musl ODBC runtime: %s\n", runtimeDir)
	return nil
}

func assetsCached(dir string, assets []apkAsset) bool {
	for _, asset := range assets {
		info, err := os.Stat(filepath.Join(dir, asset.dest))
		if err != nil || info.Size() == 0 {
			return false
		}
	}
	return true
}

// extractApkAssets 从 apk（多段 gzip + tar）中按文件名正则提取资产。
// 目标文件名来自代码里的固定清单，不使用归档内的路径，避免路径穿越。
func extractApkAssets(client *http.Client, apkURL string, assets []apkAsset, destRoot string) error {
	response, err := client.Get(apkURL)
	if err != nil {
		return fmt.Errorf("GET %s: %w", apkURL, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", apkURL, response.Status)
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("读取 apk: %w", err)
	}

	found := make(map[string]bool, len(assets))
	for offset := 0; offset < len(payload); {
		source := bytes.NewReader(payload[offset:])
		compressed, err := gzip.NewReader(source)
		if err != nil {
			// Alpine apk 末尾可能跟非 gzip 的签名段；所需资产已取到即可结束。
			break
		}
		compressed.Multistream(false)
		reader := tar.NewReader(compressed)
		for {
			header, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("解压 tar: %w", err)
			}
			if header.Typeflag != tar.TypeReg {
				continue
			}
			name := filepath.Base(header.Name)
			for _, asset := range assets {
				if found[asset.dest] || !asset.source.MatchString(name) {
					continue
				}
				data, err := io.ReadAll(io.LimitReader(reader, 32<<20))
				if err != nil {
					return fmt.Errorf("读取 %s: %w", name, err)
				}
				if len(data) == 0 {
					return fmt.Errorf("资产 %s 为空", name)
				}
				if err := os.WriteFile(filepath.Join(destRoot, asset.dest), data, asset.permission); err != nil {
					return fmt.Errorf("写出 %s: %w", asset.dest, err)
				}
				found[asset.dest] = true
			}
		}
		consumed := len(payload) - offset - source.Len()
		if consumed <= 0 {
			break
		}
		offset += consumed
	}
	missing := make([]string, 0)
	for _, asset := range assets {
		if !found[asset.dest] {
			missing = append(missing, asset.source.String())
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("apk %s 缺少资产: %s", apkURL, strings.Join(missing, ", "))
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
