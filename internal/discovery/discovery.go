// Package discovery 实现本机 DuckDB Quack 服务器的自动发现。
//
// 两种发现方式：
//   - 端口扫描：依次探测候选端口，对打开的端口发 GET /，
//     若响应体含 "DuckDB Quack RPC endpoint" 则判定为运行中的 Quack 服务。
//     识别不需要 token（Quack 的 / 路径是公开的自描述端点）。
//   - 路径扫描：在指定目录下按深度搜索 lqs.env 文件，
//     解析出随包内置的 duckdb 引擎信息，作为「可启动」的潜在服务器。
//
// 发现结果统一为 DiscoveredServer 列表，供 Web 控制台与宿主（go-table1）消费。
package discovery

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-tab/lqs/client"
	"github.com/go-tab/lqs/internal/daemon"
)

// ServerType 区分发现结果的类型。
type ServerType string

const (
	// ServerRunning 表示通过端口扫描发现的、当前正在运行的 Quack 服务。
	ServerRunning ServerType = "running"
	// ServerPotential 表示通过路径扫描发现的、可由 lqs daemon 启动的内置引擎。
	ServerPotential ServerType = "potential"
)

// DiscoveredServer 是一台被发现的 DuckDB Quack 服务器。
// 运行中服务器与潜在服务器共享同一结构，各自填充相关字段。
type DiscoveredServer struct {
	ID        string     `json:"id"`
	Type      ServerType `json:"type"`
	Name      string     `json:"name"`
	Reachable bool       `json:"reachable"`

	// 运行中服务器字段
	Address string `json:"address,omitempty"`
	Port    int    `json:"port,omitempty"`
	URI     string `json:"uri,omitempty"`
	Version string `json:"version,omitempty"`
	// Token 是该服务器的认证 token；仅当 Lqs 已知时填充（如内嵌服务）。
	// 外部发现的服务器此字段为空，需调用方自行提供。
	Token string `json:"token,omitempty"`

	// 潜在服务器字段（来自 lqs.env）
	CLIPath       string `json:"cli_path,omitempty"`
	EnvPath       string `json:"env_path,omitempty"`
	ExtDir        string `json:"ext_dir,omitempty"`
	Platform      string `json:"platform,omitempty"`
	DuckDBVersion string `json:"duckdb_version,omitempty"`

	// 通用字段
	TokenRequired bool      `json:"token_required"`
	Error         string    `json:"error,omitempty"`
	DiscoveredAt  time.Time `json:"discovered_at"`
}

// Options 控制发现行为。
type Options struct {
	// Ports 是要扫描的端口列表，默认 [9495, 9494]（内嵌服务端口优先）。
	Ports []int
	// PortRange 是端口范围 [start, end]，与 Ports 合并；为空表示不扫范围。
	PortRange [2]int
	// ScanPaths 是路径扫描的根目录，默认 [当前目录, 可执行文件目录]。
	ScanPaths []string
	// ScanDepth 是路径扫描的最大深度，默认 3。
	ScanDepth int
	// Timeout 是单端口探测的超时，默认 500ms。
	Timeout time.Duration
	// Token 是可选的探测 token；非空时对运行中服务器做 SELECT 1 验证并尝试取版本。
	Token string
	// KnownTokens 是已知端口对应的 token（如内嵌服务 9495）。
	// 发现这些端口的服务器时，自动填充 Token 字段并用其探测版本。
	KnownTokens map[int]string
}

// DefaultOptions 返回默认发现配置：扫 9495（内嵌）和 9494，扫当前目录与可执行目录，深度 3。
func DefaultOptions() Options {
	paths := []string{"."}
	if exe, err := os.Executable(); err == nil {
		paths = append(paths, filepath.Dir(exe))
	}
	return Options{
		Ports:     []int{9495, 9494},
		ScanPaths: paths,
		ScanDepth: 3,
		Timeout:   500 * time.Millisecond,
	}
}

// Discover 执行端口扫描与路径扫描，合并去重后返回发现结果。
func Discover(ctx context.Context, opts Options) ([]DiscoveredServer, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 500 * time.Millisecond
	}
	if opts.ScanDepth <= 0 {
		opts.ScanDepth = 3
	}
	if len(opts.Ports) == 0 && opts.PortRange == [2]int{} {
		opts.Ports = []int{9495, 9494}
	}
	if len(opts.ScanPaths) == 0 {
		opts.ScanPaths = []string{"."}
		if exe, err := os.Executable(); err == nil {
			opts.ScanPaths = append(opts.ScanPaths, filepath.Dir(exe))
		}
	}

	results := make([]DiscoveredServer, 0)

	// 1. 端口扫描
	ports := expandPorts(opts.Ports, opts.PortRange)
	running, err := scanPorts(ctx, ports, opts.Timeout, opts.Token, opts.KnownTokens)
	if err != nil {
		return nil, fmt.Errorf("端口扫描失败: %w", err)
	}
	results = append(results, running...)

	// 2. 路径扫描（失败不阻断端口扫描结果，避免单个目录异常导致整个 discover 500）
	potential, err := scanPaths(ctx, opts.ScanPaths, opts.ScanDepth)
	if err != nil {
		log.Printf("discovery: 路径扫描失败（已跳过，不影响端口扫描结果）: %v", err)
	} else {
		results = append(results, potential...)
	}

	now := time.Now()
	for i := range results {
		results[i].DiscoveredAt = now
	}

	return results, nil
}

// expandPorts 把显式端口列表与端口范围合并成去重后的有序列表。
// 9495（内嵌服务端口）始终排在最前。
func expandPorts(ports []int, rng [2]int) []int {
	seen := make(map[int]struct{})
	var out []int
	add := func(p int) {
		if p < 1 || p > 65535 {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	// 9495（内嵌服务）始终排在最前
	if contains(ports, 9495) || (rng[0] <= 9495 && 9495 <= rng[1]) {
		add(9495)
	}
	for _, p := range ports {
		add(p)
	}
	if rng[0] > 0 && rng[1] >= rng[0] {
		for p := rng[0]; p <= rng[1]; p++ {
			add(p)
		}
	}
	return out
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// scanPorts 探测每个端口：TCP 连通后发 GET /，靠特征串识别 Quack。
// knownTokens 中已知的端口会自动填充 Token 字段，并用该 token 探测版本。
func scanPorts(ctx context.Context, ports []int, timeout time.Duration, token string, knownTokens map[int]string) ([]DiscoveredServer, error) {
	// 不走系统代理：发现只针对本机回环地址，代理会干扰连接判断。
	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   timeout,
			KeepAlive: 0,
		}).DialContext,
		DisableKeepAlives: true,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout + 500*time.Millisecond,
	}

	var results []DiscoveredServer
	for _, port := range ports {
		if err := ctx.Err(); err != nil {
			break
		}
		host := "127.0.0.1"
		addr := net.JoinHostPort(host, strconv.Itoa(port))

		// 先 TCP 探测，快速跳过关闭的端口
		conn, err := net.DialTimeout("tcp", addr, timeout)
		if err != nil {
			continue
		}
		_ = conn.Close()

		// 端口开放，发 GET / 识别是否 Quack
		uri := fmt.Sprintf("http://%s/", addr)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		_ = resp.Body.Close()
		if !isQuackResponse(string(body)) {
			continue
		}

		server := DiscoveredServer{
			ID:            fmt.Sprintf("running-%s-%d", host, port),
			Type:          ServerRunning,
			Name:          fmt.Sprintf("Quack @ %s:%d", host, port),
			Reachable:     true,
			Address:       host,
			Port:          port,
			URI:           fmt.Sprintf("quack://%s:%d", host, port),
			TokenRequired: true,
		}

		// 优先用 knownTokens 中的 token（内嵌服务），其次用传入的 token
		probeToken := token
		if kt, ok := knownTokens[port]; ok && kt != "" {
			server.Token = kt
			probeToken = kt
		}

		// 有 token 时做 SELECT version() 验证并取版本
		if probeToken != "" {
			if ver, err := probeQuackVersion(ctx, addr, probeToken); err == nil {
				server.Version = ver
			}
		}

		results = append(results, server)
	}
	return results, nil
}

// isQuackResponse 通过 GET / 的响应体判断是否 Quack 服务。
// DuckDB Quack 的根路径返回 "This is a DuckDB Quack RPC endpoint..."。
func isQuackResponse(body string) bool {
	return strings.Contains(body, "DuckDB Quack RPC endpoint")
}

// probeQuackVersion 用 token 对运行中服务器做 SELECT version()，提取版本号。
// 失败不影响发现结果（只是取不到版本）。
func probeQuackVersion(ctx context.Context, addr, token string) (string, error) {
	c := &client.QuackClient{
		URI:   fmt.Sprintf("quack://%s", addr),
		Token: token,
	}
	result, err := c.Query(ctx, client.WorkerQueryRequest{
		SQL:       "SELECT version() AS v",
		MaxRows:   1,
		TimeoutMS: 3000,
	})
	if err != nil {
		return "", err
	}
	if len(result.Rows) > 0 {
		if v, ok := result.Rows[0]["v"]; ok {
			return fmt.Sprint(v), nil
		}
	}
	return "", nil
}

// scanPaths 在指定目录下按深度搜索 lqs.env，解析为潜在服务器。
func scanPaths(ctx context.Context, roots []string, maxDepth int) ([]DiscoveredServer, error) {
	var results []DiscoveredServer
	seen := make(map[string]struct{}) // 按 env 路径去重

	for _, root := range roots {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		info, err := os.Stat(absRoot)
		if err != nil || !info.IsDir() {
			continue
		}

		err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil // 跳过无权限的目录
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			// 计算深度
			rel, rerr := filepath.Rel(absRoot, path)
			if rerr != nil {
				return nil
			}
			depth := strings.Count(rel, string(os.PathSeparator)) + 1
			if depth > maxDepth {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if d.Name() != "lqs.env" {
				return nil
			}
			if _, ok := seen[path]; ok {
				return nil
			}
			seen[path] = struct{}{}

			eng, perr := daemon.EngineFromBundle(path)
			if perr != nil {
				results = append(results, DiscoveredServer{
					ID:            fmt.Sprintf("potential-%s", path),
					Type:          ServerPotential,
					Name:          fmt.Sprintf("内置引擎（解析失败）%s", filepath.Base(filepath.Dir(path))),
					Reachable:     false,
					EnvPath:       path,
					TokenRequired: true,
					Error:         perr.Error(),
				})
				return nil
			}

			results = append(results, DiscoveredServer{
				ID:            fmt.Sprintf("potential-%s", path),
				Type:          ServerPotential,
				Name:          fmt.Sprintf("内置引擎 %s/%s", eng.Platform, eng.DuckDBVersion),
				Reachable:     false,
				CLIPath:       eng.CLI,
				EnvPath:       path,
				ExtDir:        eng.ExtDir,
				Platform:      eng.Platform,
				DuckDBVersion: eng.DuckDBVersion,
				TokenRequired: true,
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}
