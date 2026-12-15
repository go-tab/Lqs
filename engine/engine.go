// Package engine 是面向宿主的内嵌 DuckDB 引擎门面（Lqs 契约第 10、11 节）。
//
// 宿主主进程调用一次 Start 即获得「发现平台包 tarball → 运行时解压 →
// 选择引擎 → 启动 Quack 服务 → 守护与状态维护」全套能力：
//
//	h, err := engine.Start(ctx, engine.Options{
//	    BundleDirs: []string{"analysis"},
//	    ExtractDir: "analysis/runtime",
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
	Port       int                     // 起始端口，默认 9495，被占用时自动递增
	OnReady    func(uri, token string) // 服务就绪后回调一次
	Logger     *log.Logger             // 守护日志输出；为空时用标准 log
}

// Status 是引擎的状态快照（契约 10.4）。
type Status struct {
	State     string // starting / running / restarting / stopped
	Port      int    // 实际监听端口，就绪前为 0
	Restarts  int    // 累计重启次数
	LastError string // 最近一次失败原因，可空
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

// Status 返回当前状态快照。
func (h *Handle) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.status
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
	h := &Handle{
		token:   token,
		cliPath: eng.CLI,
		status:  Status{State: StateStarting},
	}

	var readyOnce sync.Once
	go func() {
		runErr := daemon.Run(ctx, daemon.Config{
			Token:  token,
			Port:   opts.Port,
			Engine: eng,
			Logger: logger,
			OnPort: func(port int) {
				h.update(func(s *Status) {
					s.State = StateRunning
					s.Port = port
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
