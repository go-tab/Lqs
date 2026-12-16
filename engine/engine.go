// Package engine 是面向宿主的内嵌 DuckDB 引擎门面（Lqs 契约第 10、11 节）。
//
// 宿主主进程调用一次 Start 即获得「发现平台包 tarball → 运行时解压 →
// 选择引擎 → 启动 Quack 服务 → 守护与状态维护」全套能力：
//
//	h, err := engine.Start(ctx, engine.Options{
//	    BundleDirs: []string{"plugins/lqs"},
//	    ExtractDir: "plugins/lqs/runtime",
//	})
//	// h == nil 表示未随包提供引擎（含不支持的平台），宿主跳过即可。
//	// 就绪后用 h.URI() / h.Token() 配置 client.QuackClient。
//
// 包整体纯 Go、CGO_ENABLED=0 可编译；引擎进程始终在宿主之外，不链接 libduckdb。
package engine

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-tab/lqs/internal/bundle"
	"github.com/go-tab/lqs/internal/daemon"
)

// DefaultToken 是内嵌服务的内置默认 token（契约 7.3，开箱即用）。
const DefaultToken = "lqs-quack-token"

// 状态取值（契约 10.4）。
const (
	StateStarting   = "starting"
	StateRunning    = "running"
	StateRestarting = "restarting"
	StateStopped    = "stopped"
)

// Options 是 Start 的配置，字段语义见契约 10.2。
type Options struct {
	BundleDirs []string                // tarball 搜索目录（只扫顶层）；为空时不做 tarball 发现
	ExtractDir string                  // 解压根目录；为空时缺省为第一个搜索目录下的 runtime/
	Token      string                  // 为空时依次回退 LQS_QUACK_TOKEN、DefaultToken
	Port       int                     // 起始端口，默认 9495，被普通 TCP 服务占用时自动递增
	PortMax    int                     // 递增上限，默认 Port+100；等于 Port 时固定端口，与 Port 一起定义实例域区间
	OnReady    func(uri, token string) // 服务就绪后回调一次
	Logger     *log.Logger             // 守护日志输出；为空时用标准 log
}

// EngineEvent 是一条最近的守护事件（契约 10.4，只存内存）。
type EngineEvent struct {
	At      string `json:"at"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Status 是引擎的状态快照（契约 10.4）。前四项为 v0.3.0 起就有的字段，
// 其余为向后兼容追加的只读运行信息，供状态页展示。
type Status struct {
	State     string `json:"state"`
	Port      int    `json:"port"`
	Restarts  int    `json:"restarts"`
	LastError string `json:"last_error"`

	Platform      string `json:"platform"`
	DuckDBVersion string `json:"duckdb_version"`
	CLIPath       string `json:"cli_path"`
	EnvPath       string `json:"env_path"`
	ExtractDir    string `json:"extract_dir"`
	PID           int    `json:"pid"`

	MemoryLimit       string        `json:"memory_limit"`
	MaxTempDirSize    string        `json:"max_temp_dir_size"`
	Threads           int           `json:"threads"`
	RSSBytes          int64         `json:"rss_bytes"`
	EngineMemoryBytes int64         `json:"engine_memory_bytes"`
	TempBytes         int64         `json:"temp_bytes"`
	LastSampleAt      string        `json:"last_sample_at"`
	ActiveConnections int64         `json:"active_connections"`
	MaxConnections    int64         `json:"max_connections"`
	Events            []EngineEvent `json:"events"`
}

// Handle 是运行中引擎的句柄，方法均可并发调用。
type Handle struct {
	mu      sync.Mutex
	status  Status
	token   string
	cliPath string
}

// URI 返回 Quack 服务地址（quack://127.0.0.1:<port>）；就绪前为空串。
func (h *Handle) URI() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.status.Port <= 0 {
		return ""
	}
	return fmt.Sprintf("quack://127.0.0.1:%d", h.status.Port)
}

// Token 返回实际生效的 token。宿主不得把 token 明文写入日志。
func (h *Handle) Token() string { return h.token }

// CLIPath 返回实际使用的 DuckDB CLI 绝对路径。
func (h *Handle) CLIPath() string { return h.cliPath }

// Status 返回当前状态快照（只读副本，事件列表一并拷贝）。
func (h *Handle) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.status
	s.Events = append([]EngineEvent(nil), h.status.Events...)
	return s
}

func (h *Handle) update(fn func(*Status)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fn(&h.status)
}

// Start 解析并启动内嵌引擎，守护 goroutine 随 ctx 取消而停止。
// 未发现任何可用引擎（含 windows 平台）时返回 (nil, nil)，不视为错误；
// 解压或解析失败时如实返回错误，宿主可记日志后继续运行。
func Start(ctx context.Context, opts Options) (*Handle, error) {
	logger := opts.Logger
	if logger == nil {
		logger = log.Default()
	}
	if runtime.GOOS == "windows" {
		logger.Printf("lqs engine: Windows 暂不支持引擎守护，跳过内嵌分析引擎")
		return nil, nil
	}

	eng, err := resolveEngine(opts, logger)
	if err != nil {
		return nil, err
	}
	if eng == nil {
		return nil, nil
	}

	token := resolveToken(opts.Token)
	memLimit, tempLimit, threads := daemon.DefaultLimits()
	h := &Handle{
		token:   token,
		cliPath: eng.CLI,
		status: Status{
			State:          StateStarting,
			Platform:       eng.Platform,
			DuckDBVersion:  eng.DuckDBVersion,
			CLIPath:        eng.CLI,
			EnvPath:        eng.EnvPath,
			ExtractDir:     extractDirOf(eng.EnvPath),
			MemoryLimit:    memLimit,
			MaxTempDirSize: tempLimit,
			Threads:        threads,
		},
	}

	var readyOnce sync.Once
	go func() {
		runErr := daemon.Run(ctx, daemon.Config{
			Token:   token,
			Port:    opts.Port,
			PortMax: opts.PortMax,
			Engine:  eng,
			Logger:  logger,
			OnPort: func(port, pid int) {
				h.update(func(s *Status) {
					s.State = StateRunning
					s.Port = port
					s.PID = pid
				})
				readyOnce.Do(func() {
					if opts.OnReady != nil {
						opts.OnReady(h.URI(), token)
					}
				})
			},
			OnRestart: func(_ int, lastErr string) {
				h.update(func(s *Status) {
					s.State = StateRestarting
					s.Restarts++
					s.LastError = lastErr
				})
			},
			OnSample: func(m daemon.Metrics) {
				h.update(func(s *Status) {
					s.RSSBytes = m.RSSBytes
					s.EngineMemoryBytes = m.EngineMemoryBytes
					s.TempBytes = m.TempBytes
					s.MemoryLimit = m.MemoryLimit
					s.MaxTempDirSize = m.MaxTempDirSize
					s.Threads = m.Threads
					s.LastSampleAt = m.At.Format(time.RFC3339)
					s.ActiveConnections = m.ActiveConnections
					s.MaxConnections = m.MaxConnections
				})
			},
			OnEvent: func(kind, message string) {
				h.update(func(s *Status) {
					s.Events = append(s.Events, EngineEvent{
						At:      time.Now().Format(time.RFC3339),
						Kind:    kind,
						Message: message,
					})
					if len(s.Events) > 20 {
						s.Events = s.Events[len(s.Events)-20:]
					}
				})
			},
		})
		h.update(func(s *Status) {
			s.State = StateStopped
			if runErr != nil {
				s.LastError = runErr.Error()
			}
		})
	}()
	return h, nil
}

// extractDirOf 从 <解压根>/v<版本>-<平台>/lqs.env 反推解压根目录。
func extractDirOf(envPath string) string {
	if envPath == "" {
		return ""
	}
	return filepath.Dir(filepath.Dir(envPath))
}

// resolveEngine 按契约 7.2 优先级解析引擎；前两项未命中时走 tarball 发现与解压。
// 全部未命中返回 (nil, nil)。
func resolveEngine(opts Options, logger *log.Logger) (*daemon.Engine, error) {
	if eng, err := daemon.ResolveEngine(); err == nil {
		return eng, nil
	}

	if len(opts.BundleDirs) == 0 {
		return nil, nil
	}
	candidates, err := bundle.Find(opts.BundleDirs)
	if err != nil {
		return nil, err
	}
	selected := bundle.SelectForHost(candidates, runtime.GOOS, runtime.GOARCH)
	if selected == nil {
		return nil, nil
	}

	extractDir := opts.ExtractDir
	if extractDir == "" {
		extractDir = filepath.Join(opts.BundleDirs[0], "runtime")
	}
	envPath, err := bundle.EnsureExtracted(*selected, extractDir)
	if err != nil {
		return nil, err
	}
	logger.Printf("lqs engine: 平台包已就位 %s（%s %s）", envPath, selected.Platform, selected.Version)
	return daemon.EngineFromBundle(envPath)
}

// resolveToken 按契约 10.2：显式配置 → 环境变量 → 内置默认。
func resolveToken(explicit string) string {
	if t := strings.TrimSpace(explicit); t != "" {
		return t
	}
	if t := strings.TrimSpace(os.Getenv("LQS_QUACK_TOKEN")); t != "" {
		return t
	}
	return DefaultToken
}
