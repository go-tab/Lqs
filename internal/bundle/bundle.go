// Package bundle 负责平台包 tarball 的发现、选择与运行时解压。
//
// 它实现 Lqs 契约第 11 节：按命名规则扫描搜索目录顶层的
// duckdb-cli-v<version>-<platform>.tar.gz，按当前平台选出候选，
// 幂等解压到 <extractDir>/v<version>-<platform>/ 并返回包内 lqs.env 路径。
// 纯 Go（archive/tar + compress/gzip），不依赖外部解压命令。
package bundle

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Bundle 描述一个符合命名规则的平台包 tarball。
type Bundle struct {
	Path     string // tarball 绝对路径
	Version  string // 如 v2.0.1
	Platform string // 如 linux_amd64_musl
}

// namePattern 匹配契约第 7 节的资产命名：duckdb-cli-v<version>-<platform>.tar.gz。
var namePattern = regexp.MustCompile(`^duckdb-cli-v(\d+\.\d+\.\d+)-([a-z0-9_]+)\.tar\.gz$`)

// maxFileSize 单个解压文件的大小上限，防御异常包拖垮宿主磁盘。
const maxFileSize = 1 << 30 // 1 GiB

// Find 扫描 dirs 顶层符合命名规则的 tarball（不递归），返回解析后的候选列表。
// 目录不存在时跳过；同名文件出现在多个目录时全部保留，由 SelectForHost 取舍。
func Find(dirs []string) ([]Bundle, error) {
	var out []Bundle
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("读取目录失败 %s: %w", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			m := namePattern.FindStringSubmatch(e.Name())
			if m == nil {
				continue
			}
			abs, err := filepath.Abs(filepath.Join(dir, e.Name()))
			if err != nil {
				return nil, err
			}
			out = append(out, Bundle{Path: abs, Version: "v" + m[1], Platform: m[2]})
		}
	}
	return out, nil
}

// SelectForHost 按契约 11.1 从候选中选出匹配当前平台的包：
// linux 优先 musl 变体（自带加载器），其次原生；darwin 取 osx_<arch>；
// 其余平台返回 nil。同一平台多个版本时取最高版本。
func SelectForHost(candidates []Bundle, goos, goarch string) *Bundle {
	var preferred, fallback string
	switch goos {
	case "linux":
		preferred = "linux_" + goarch + "_musl"
		fallback = "linux_" + goarch
	case "darwin":
		preferred = "osx_" + goarch
	default:
		return nil
	}
	var best *Bundle
	bestRank := -1
	for i := range candidates {
		c := &candidates[i]
		rank := -1
		switch c.Platform {
		case preferred:
			rank = 1
		case fallback:
			rank = 0
		}
		if rank < 0 {
			continue
		}
		if best == nil || rank > bestRank || (rank == bestRank && compareVersion(c.Version, best.Version) > 0) {
			best = c
			bestRank = rank
		}
	}
	return best
}

// compareVersion 比较 v<major>.<minor>.<patch> 形式的版本号。
func compareVersion(a, b string) int {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < 3; i++ {
		na, _ := strconv.Atoi(pa[i])
		nb, _ := strconv.Atoi(pb[i])
		if na != nb {
			return na - nb
		}
	}
	return 0
}

// EnsureExtracted 幂等解压 b 到 extractDir/v<version>-<platform>/，
// 返回解压后 lqs.env 的绝对路径。目标已存在且版本一致时直接复用。
func EnsureExtracted(b Bundle, extractDir string) (string, error) {
	if extractDir == "" {
		return "", fmt.Errorf("解压目录为空")
	}
	target := filepath.Join(extractDir, b.Version+"-"+b.Platform)
	envPath := filepath.Join(target, "lqs.env")

	if existing, err := readEnvVersion(envPath); err == nil && existing == b.Version {
		return envPath, nil
	}

	if err := os.MkdirAll(extractDir, 0755); err != nil {
		return "", fmt.Errorf("创建解压目录失败: %w", err)
	}
	tmp, err := os.MkdirTemp(extractDir, ".extract-*")
	if err != nil {
		return "", fmt.Errorf("创建临时解压目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)

	if err := extractTarGz(b.Path, tmp); err != nil {
		return "", fmt.Errorf("解压平台包失败 %s: %w", b.Path, err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "lqs.env")); err != nil {
		return "", fmt.Errorf("平台包缺少 lqs.env（契约第 7 节）: %s", b.Path)
	}
	if err := restoreExecBits(tmp); err != nil {
		return "", err
	}

	// 先解压到临时目录再替换目标：旧版本目录整体移除后改名就位。
	if err := os.RemoveAll(target); err != nil {
		return "", fmt.Errorf("清理旧解压目录失败: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", fmt.Errorf("就位解压目录失败: %w", err)
	}
	return envPath, nil
}

// readEnvVersion 从 lqs.env 读取 LQS_DUCKDB_VERSION；文件不存在或无该字段时报错。
func readEnvVersion(envPath string) (string, error) {
	data, err := os.ReadFile(envPath)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "LQS_DUCKDB_VERSION=") {
			v := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "LQS_DUCKDB_VERSION=")), `"'`)
			if v == "" {
				return "", fmt.Errorf("lqs.env 的 LQS_DUCKDB_VERSION 为空")
			}
			return v, nil
		}
	}
	return "", fmt.Errorf("lqs.env 缺少 LQS_DUCKDB_VERSION")
}

// extractTarGz 把 tarball 解压到 dest，拒绝绝对路径与 .. 穿越，只接受目录与普通文件。
func extractTarGz(tarball, dest string) error {
	f, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip 头损坏: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取 tar 条目失败: %w", err)
		}
		rel, err := safeRelPath(hdr.Name)
		if err != nil {
			return err
		}
		path := filepath.Join(dest, rel)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				return err
			}
			if err := writeFile(path, tr, hdr.FileInfo().Mode()); err != nil {
				return err
			}
		default:
			return fmt.Errorf("平台包含不支持的条目类型 %q: %s", hdr.Typeflag, hdr.Name)
		}
	}
}

// safeRelPath 校验 tar 条目名必须是包内相对路径（tar-slip 守卫）。
func safeRelPath(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("tar 条目名为空")
	}
	if filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) {
		return "", fmt.Errorf("拒绝绝对路径条目: %s", name)
	}
	clean := filepath.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("拒绝越界路径条目: %s", name)
	}
	return clean, nil
}

// writeFile 落盘单个文件，保留 tar 内权限并限制大小。
func writeFile(path string, r io.Reader, mode os.FileMode) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode.Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	n, err := io.Copy(out, io.LimitReader(r, maxFileSize+1))
	if err != nil {
		return err
	}
	if n > maxFileSize {
		return fmt.Errorf("文件超过大小上限: %s", path)
	}
	return nil
}

// restoreExecBits 恢复 lqs.env 声明的 CLI 与加载器的可执行位，
// 避免打包/传输环节丢失权限导致引擎无法启动。
func restoreExecBits(root string) error {
	data, err := os.ReadFile(filepath.Join(root, "lqs.env"))
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		var rel string
		switch {
		case strings.HasPrefix(line, "LQS_CLI="):
			rel = strings.TrimPrefix(line, "LQS_CLI=")
		case strings.HasPrefix(line, "LQS_LOADER="):
			rel = strings.TrimPrefix(line, "LQS_LOADER=")
		default:
			continue
		}
		rel = strings.Trim(strings.TrimSpace(rel), `"'`)
		if rel == "" {
			continue
		}
		if _, err := safeRelPath(rel); err != nil {
			return fmt.Errorf("lqs.env 声明了非法路径: %w", err)
		}
		path := filepath.Join(root, rel)
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("lqs.env 声明的文件不存在: %s", path)
		}
		if err := os.Chmod(path, 0755); err != nil {
			return err
		}
	}
	return nil
}
