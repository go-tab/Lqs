// Package daemon 负责启动并守护独立的 DuckDB Quack 服务进程。
//
// 它实现 Lqs 契约第 7 节：按优先级选择引擎、以 Quack 服务方式启动、
// 就绪探测 9495、进程异常退出后自动重启。引擎始终运行在宿主进程之外，
// 宿主只通过 client.QuackClient 访问，不链接 libduckdb。
package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Engine 描述一个已解析的 DuckDB 引擎及其运行所需的附属资源。
type Engine struct {
	CLI           string // duckdb 可执行文件绝对路径
	Loader        string // musl 动态加载器路径（仅 musl 平台，可为空）
	ExtDir        string // 离线扩展目录绝对路径
	LibDir        string // musl 运行时库目录（可为空）
	ODBCConf      string // odbcinst.ini 路径（可为空）
	Platform      string // 平台名，如 osx_arm64 / linux_amd64_musl
	DuckDBVersion string // 如 v2.0.1
	EnvPath       string // 随包引擎的 lqs.env 绝对路径（供状态页展示部署位置，可为空）
}

// ResolveEngine 按契约 7.2 的优先级解析 DuckDB 引擎：
//  1. 环境变量 LQS_DUCKDB_BIN 显式指定的可执行文件；
//  2. PATH 中可执行的 duckdb；
//  3. 随包内置的 bin/duckdb/v<version>/<platform>/duckdb（需 lqs.env）。
//
// lqs.env 的查找顺序：LQS_ENV_FILE 环境变量 → 可执行文件同目录 → 当前目录。
// 找不到 lqs.env 时跳过内置引擎，仅尝试前两项。
func ResolveEngine() (*Engine, error) {
	if bin := strings.TrimSpace(os.Getenv("LQS_DUCKDB_BIN")); bin != "" {
		eng, err := engineFromExplicitBin(bin)
		if err == nil {
			return eng, nil
		}
	}

	if bin, err := exec.LookPath("duckdb"); err == nil {
		return engineFromPATH(bin)
	}

	eng, err := EngineFromBundle(findLQSEnv())
	if err != nil {
		return nil, fmt.Errorf("未找到 DuckDB 引擎（已尝试 LQS_DUCKDB_BIN、PATH、随包内置）: %w", err)
	}
	return eng, nil
}

// findLQSEnv 按优先级返回 lqs.env 的路径；找不到时返回空串。
//
// 查找顺序：
//  1. 环境变量 LQS_ENV_FILE 显式指定的路径；
//  2. 可执行文件同目录下的 lqs.env（生产部署形态）；
//  3. 当前工作目录下的 lqs.env；
//  4. 当前工作目录的 dist/lqs.env（开发态：make serve / make air / go run 时
//     平台包产物落在 dist/，此条让内置 daemon 开箱即用）。
func findLQSEnv() string {
	if p := strings.TrimSpace(os.Getenv("LQS_ENV_FILE")); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "lqs.env")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	for _, rel := range []string{"lqs.env", filepath.Join("dist", "lqs.env")} {
		if _, err := os.Stat(rel); err == nil {
			abs, _ := filepath.Abs(rel)
			return abs
		}
	}
	return ""
}

// engineFromExplicitBin 处理 LQS_DUCKDB_BIN 显式指定的路径。
func engineFromExplicitBin(bin string) (*Engine, error) {
	abs, err := filepath.Abs(bin)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("LQS_DUCKDB_BIN 指向的文件不存在: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("LQS_DUCKDB_BIN 指向目录而非可执行文件: %s", abs)
	}
	return &Engine{CLI: abs}, nil
}

// engineFromPATH 处理 PATH 中找到的 duckdb。
func engineFromPATH(bin string) (*Engine, error) {
	abs, err := filepath.Abs(bin)
	if err != nil {
		return nil, err
	}
	return &Engine{CLI: abs}, nil
}

// EngineFromBundle 从 lqs.env 解析随包内置引擎。
func EngineFromBundle(envPath string) (*Engine, error) {
	if envPath == "" {
		return nil, fmt.Errorf("未找到 lqs.env")
	}
	vars, err := parseEnvFile(envPath)
	if err != nil {
		return nil, fmt.Errorf("解析 lqs.env 失败: %w", err)
	}
	bundleRoot, err := filepath.Abs(filepath.Dir(envPath))
	if err != nil {
		return nil, err
	}

	cliRel := vars["LQS_CLI"]
	if cliRel == "" {
		return nil, fmt.Errorf("lqs.env 缺少 LQS_CLI")
	}
	cli := filepath.Join(bundleRoot, cliRel)
	if _, err := os.Stat(cli); err != nil {
		return nil, fmt.Errorf("lqs.env 声明的 CLI 不存在: %s", cli)
	}

	eng := &Engine{
		CLI:           cli,
		Platform:      vars["LQS_PLATFORM"],
		DuckDBVersion: vars["LQS_DUCKDB_VERSION"],
		EnvPath:       filepath.Join(bundleRoot, "lqs.env"),
	}

	if extDir := vars["LQS_EXT_DIR"]; extDir != "" {
		eng.ExtDir = filepath.Join(bundleRoot, extDir)
	}
	if loader := vars["LQS_LOADER"]; loader != "" {
		eng.Loader = filepath.Join(bundleRoot, loader)
	}
	if libDir := vars["LQS_LIB_DIR"]; libDir != "" {
		eng.LibDir = filepath.Join(bundleRoot, libDir)
	}
	if odbc := vars["LQS_ODBC_CONF"]; odbc != "" {
		eng.ODBCConf = filepath.Join(bundleRoot, odbc)
	}
	return eng, nil
}

// parseEnvFile 解析 KEY=VALUE 格式的 env 文件（忽略空行和 # 注释）。
func parseEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	result := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		value := strings.Trim(strings.TrimSpace(line[eq+1:]), `"'`)
		result[key] = value
	}
	return result, nil
}
