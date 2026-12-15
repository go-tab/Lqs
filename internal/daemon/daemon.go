package daemon

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/go-tab/lqs/client"
)

const (
	defaultPort         = 9495
	defaultReadyTimeout = 30 * time.Second
	defaultRetryDelay   = 2 * time.Second
	defaultHealthPeriod = 5 * time.Second
	defaultToken        = "lqs-quack-token"

	// 引擎资源限额（契约 7.2.1）：默认定死，集中一处，不提供宿主配置项。
	defaultMemoryLimit    = "4GB"
	defaultMaxTempDirSize = "4GB"
	defaultMaxExecTimeMS  = 600000
	defaultMaxThreads     = 4
)

// Config 是守护进程的运行配置。
type Config struct {
	Token        string                             // Quack 认证 token；为空时使用默认 token（内嵌服务免手动配置）
	Port         int                                // Quack 起始监听端口，默认 9495；被普通 TCP 服务占用时递增
	PortMax      int                                // 自动递增的端口上限，默认起始端口 +100
	ReadyTimeout time.Duration                      // 启动后等待就绪的超时
	RetryDelay   time.Duration                      // 进程退出后重启前的等待
	HealthPeriod time.Duration                      // 就绪后健康检查周期
	Engine       *Engine                            // 已解析的引擎；为空时调用 ResolveEngine
	Logger       *log.Logger                        // 守护日志输出；为空时用标准 log
	OnPort       func(port, pid int)                // 实际监听端口与引擎进程号确定后回调
	OnRestart    func(restarts int, lastErr string) // 每次进入重启前回调（供宿主维护状态）
	OnSample     func(Metrics)                      // 周期采样结果（只读，供状态页展示）
	OnEvent      func(kind, message string)         // 守护事件（供状态页展示最近事件）
}

// Run 启动 Quack 服务并持续守护，直到 ctx 被取消。
// token 为空时使用默认 token，保证内嵌服务开箱即用（后续版本将引入 token 管理与 RBAC）。
// 先取跨进程单例锁，再按契约 7.3.1 选端口；实际端口通过 OnPort 回调通知。
// 一次 Run 只使用一个端口，重启复用同一端口，不会并排出第二个分析服务。
func Run(ctx context.Context, cfg Config) error {
	token := strings.TrimSpace(cfg.Token)
	if token == "" {
		token = defaultToken
	}

	eng := cfg.Engine
	if eng == nil {
		resolved, err := ResolveEngine()
		if err != nil {
			return err
		}
		eng = resolved
	}

	startPort := cfg.Port
	if startPort <= 0 {
		startPort = defaultPort
	}
	portMax := cfg.PortMax
	if portMax <= 0 {
		portMax = startPort + 100
	}

	// 实例域 = (CLI 原始路径, 端口区间)：锁与清扫都只在该域内生效。
	lock, previous, err := acquireInstance(eng.CLI, startPort)
	if err != nil {
		notifyEvent(cfg, "instance_busy", err.Error())
		return err
	}
	defer lock.release()

	// 启动前清扫本域的历史遗留 Quack 服务（含连不上的僵死进程），复用端口而非另起一个。
	sweepOrphans(ctx, cfg, eng.CLI, startPort, portMax, previous)

	readyTimeout := cfg.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = defaultReadyTimeout
	}
	retryDelay := cfg.RetryDelay
	if retryDelay <= 0 {
		retryDelay = defaultRetryDelay
	}
	healthPeriod := cfg.HealthPeriod
	if healthPeriod <= 0 {
		healthPeriod = defaultHealthPeriod
	}

	// 按契约 7.3.1 选端口：普通 TCP 占用递增，Quack 服务只认本实例遗留，其余拒绝。
	port, err := selectPort(ctx, cfg, startPort, portMax, previous)
	if err != nil {
		return err
	}

	cfg.logf("lqs daemon: 引擎=%s 平台=%s 版本=%s 端口=%d 限额=%s/%s",
		eng.CLI, eng.Platform, eng.DuckDBVersion, port, defaultMemoryLimit, defaultMaxTempDirSize)
	notifyEvent(cfg, "starting", fmt.Sprintf("启动引擎（%s %s，端口 %d）", eng.Platform, eng.DuckDBVersion, port))

	// 一个周期同时完成探活与指标采样；采样失败只记录，不影响探活与重启判定。
	probe := func(probeCtx context.Context, pid int) error {
		if err := probeQuack(probeCtx, port, token); err != nil {
			return err
		}
		if cfg.OnSample == nil {
			return nil
		}
		m, err := collectMetrics(probeCtx, port, token, pid)
		if err != nil {
			cfg.logf("lqs daemon: 指标采样失败: %v", err)
			return nil
		}
		cfg.OnSample(m)
		if m.RSSBytes > limitAlertRSS || m.TempBytes > limitAlertTemp {
			notifyEvent(cfg, "limit", fmt.Sprintf("资源占用接近限额：RSS=%d 临时目录=%d", m.RSSBytes, m.TempBytes))
		}
		return nil
	}

	restartCount := 0
	for {
		if err := ctx.Err(); err != nil {
			cfg.logf("lqs daemon: 收到退出信号，停止守护")
			notifyEvent(cfg, "stopped", "守护停止，引擎随主进程退出")
			return nil
		}

		if restartCount > 0 {
			cfg.logf("lqs daemon: 第 %d 次重启，等待 %v", restartCount, retryDelay)
			notifyEvent(cfg, "restart", fmt.Sprintf("第 %d 次重启", restartCount))
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(retryDelay):
			}
		}

		cmd, err := startQuack(eng, token, port)
		if err != nil {
			cfg.logf("lqs daemon: 启动失败: %v", err)
			notifyEvent(cfg, "failed", "引擎启动失败: "+err.Error())
			restartCount++
			notifyRestart(cfg, restartCount, err.Error())
			continue
		}

		// 记录引擎 PID 与实际端口，主进程被强杀后用于识别并回收本实例遗留。
		if err := lock.save(instanceState{
			OwnerPID: os.Getpid(), EnginePID: cmd.Process.Pid, Port: port, CLI: eng.CLI,
		}); err != nil {
			cfg.logf("lqs daemon: 记录实例状态失败: %v", err)
		}

		// 等待就绪
		if err := waitReady(ctx, port, token, readyTimeout); err != nil {
			cfg.logf("lqs daemon: 就绪超时，终止进程: %v", err)
			notifyEvent(cfg, "failed", "就绪超时: "+err.Error())
			terminateProcess(cmd)
			_ = cmd.Wait()
			restartCount++
			notifyRestart(cfg, restartCount, err.Error())
			continue
		}

		// 只认本守护刚拉起的进程；同端口上的残留服务就绪不算自己的就绪。
		if !processAlive(cmd.Process.Pid) {
			cfg.logf("lqs daemon: 引擎进程已退出，拒绝把同端口服务误判为就绪")
			notifyEvent(cfg, "failed", "就绪探测命中了非本守护管理的服务")
			terminateProcess(cmd)
			_ = cmd.Wait()
			restartCount++
			notifyRestart(cfg, restartCount, "引擎进程已退出")
			continue
		}

		cfg.logf("lqs daemon: Quack 服务就绪 :%d", port)
		notifyEvent(cfg, "ready", fmt.Sprintf("Quack 服务就绪 :%d", port))
		restartCount = 0
		if cfg.OnPort != nil {
			cfg.OnPort(port, cmd.Process.Pid)
		}

		// 等待进程退出、上下文取消或周期探活失败（进程存活但服务失活也要重启）。
		exitErr, healthErr, stopped := supervise(ctx, cmd, healthPeriod, func(probeCtx context.Context) error {
			return probe(probeCtx, cmd.Process.Pid)
		})
		if stopped {
			cfg.logf("lqs daemon: 上下文取消，进程已退出")
			notifyEvent(cfg, "stopped", "守护停止，引擎随主进程退出")
			return nil
		}
		if healthErr != nil {
			cfg.logf("lqs daemon: 周期探活失败，终止进程并重启: %v", healthErr)
			notifyEvent(cfg, "probe_failed", "探活失败: "+healthErr.Error())
			restartCount++
			notifyRestart(cfg, restartCount, healthErr.Error())
			continue
		}
		if exitErr != nil {
			cfg.logf("lqs daemon: 进程异常退出: %v", exitErr)
			notifyEvent(cfg, "exited", "进程异常退出: "+exitErr.Error())
			notifyRestart(cfg, restartCount+1, exitErr.Error())
		} else {
			cfg.logf("lqs daemon: 进程退出（exit 0）")
			notifyEvent(cfg, "exited", "进程退出（exit 0）")
			notifyRestart(cfg, restartCount+1, "进程退出（exit 0）")
		}
		restartCount++
	}
}

// healthProbe 是一次服务探活；返回非 nil 表示服务失活。
type healthProbe func(ctx context.Context) error

// supervise 在进程退出、ctx 取消或周期探活失败时返回。探活失败会先终止进程再返回，
// 交由 Run 的重启流程拉起，避免进程存活但 Quack 服务不可用的僵死状态。
func supervise(ctx context.Context, cmd *exec.Cmd, period time.Duration, probe healthProbe) (exitErr, healthErr error, stopped bool) {
	exitCh := make(chan error, 1)
	go func() { exitCh <- cmd.Wait() }()

	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			terminateProcess(cmd)
			<-exitCh
			return nil, nil, true
		case err := <-exitCh:
			return err, nil, false
		case <-ticker.C:
			probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := probe(probeCtx)
			cancel()
			if err != nil {
				terminateProcess(cmd)
				return <-exitCh, err, false
			}
		}
	}
}

// notifyRestart 在重启前回调宿主（可选），供其维护状态快照。
func notifyRestart(cfg Config, restarts int, lastErr string) {
	if cfg.OnRestart != nil {
		cfg.OnRestart(restarts, lastErr)
	}
}

// notifyEvent 上报守护事件（可选），只用于状态页展示，不含 token。
func notifyEvent(cfg Config, kind, message string) {
	if cfg.OnEvent != nil {
		cfg.OnEvent(kind, message)
	}
}

// logf 输出守护日志；未配置 Logger 时用标准 log。
func (cfg Config) logf(format string, args ...interface{}) {
	if cfg.Logger != nil {
		cfg.Logger.Printf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// startQuack 以 Quack 服务方式启动 DuckDB CLI。
// musl 平台用加载器启动动态链接的 CLI；其余平台直接执行。
// 不用 CommandContext：context 取消必须由 supervise 走进程组终止，
// 否则 Go 内部只会 kill 单个 PID，可能留下子进程。
func startQuack(eng *Engine, token string, port int) (*exec.Cmd, error) {
	args := buildQuackArgs(eng, token, port)

	var cmd *exec.Cmd
	if eng.Loader != "" {
		// musl 平台：ld-musl-<arch>.so.1 <duckdb> -cmd ...
		cmd = exec.Command(eng.Loader, append([]string{eng.CLI}, args...)...)
	} else {
		cmd = exec.Command(eng.CLI, args...)
	}

	// 保持 stdin 打开，避免 CLI 因 stdin EOF 退出。
	// 用 OS 级管道：子进程持有读端，父进程持有写端且永不关闭，
	// 子进程读 stdin 将永久阻塞而不会收到 EOF。
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdin = pr
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// 运行环境：musl 运行时库目录与 ODBC 驱动注册只作用于引擎进程。
	cmd.Env = os.Environ()
	if eng.LibDir != "" {
		cmd.Env = append(cmd.Env, "LD_LIBRARY_PATH="+eng.LibDir)
	}
	if eng.ODBCConf != "" {
		cmd.Env = append(cmd.Env, "ODBCINSTINI="+eng.ODBCConf)
	}

	// 新进程组，便于整体终止（平台相关，见 proc_unix.go / proc_windows.go）
	setProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}
	// 子进程已拿到读端的副本，父进程关闭自己的读端避免泄漏。
	_ = pr.Close()
	// 把写端作为额外 FD 交给子进程并让 cmd 持有强引用：只写 `_ = pw` 不阻止
	// GC 的 finalizer 关闭 FD，一旦写端关闭，CLI 的 stdin 收到 EOF 就会退出（exit 0）。
	keepStdinOpen(cmd, pw)
	return cmd, nil
}

// buildQuackArgs 是引擎启动设置的唯一集中点（契约 7.2.1）。
// DuckDB 以 quack 扩展提供 Quack 服务，所有客户端共享同一个 CLI 进程里的同一个实例，
// 因此这些 GLOBAL 设置只需在 -cmd 串里、quack_serve 之前设一次，对服务全程生效。
// 用 quack_serve 函数而非 -serve 参数，是因为后者默认绑定 localhost（IPv6 ::1），
// 在仅 IPv4 的环境下客户端无法连接；显式指定 127.0.0.1 确保 IPv4 可用。
func buildQuackArgs(eng *Engine, token string, port int) []string {
	_, _, threads := DefaultLimits()
	cmdParts := []string{
		fmt.Sprintf("SET memory_limit='%s'", defaultMemoryLimit),
		fmt.Sprintf("SET max_temp_directory_size='%s'", defaultMaxTempDirSize),
		fmt.Sprintf("SET threads=%d", threads),
		"SET preserve_insertion_order=false",
		fmt.Sprintf("SET max_execution_time=%d", defaultMaxExecTimeMS),
	}
	if eng.ExtDir != "" {
		cmdParts = append(cmdParts, fmt.Sprintf("SET extension_directory='%s'", eng.ExtDir))
	}
	cmdParts = append(cmdParts,
		"LOAD quack",
		"LOAD excel",
		fmt.Sprintf("CALL quack_serve('quack:127.0.0.1:%d', token => '%s', allow_other_hostname => true)", port, token),
	)
	return []string{"-cmd", strings.Join(cmdParts, "; ") + ";"}
}

// probeQuack 用 Quack 客户端执行一次 SELECT 1 探活。
func probeQuack(ctx context.Context, port int, token string) error {
	worker := &client.QuackClient{
		URI:   fmt.Sprintf("quack://127.0.0.1:%d", port),
		Token: token,
	}
	_, err := worker.Query(ctx, client.WorkerQueryRequest{SQL: "SELECT 1"})
	return err
}

// waitReady 反复尝试连接 Quack 服务并执行 SELECT 1，直到成功或超时。
func waitReady(ctx context.Context, port int, token string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("等待 Quack 服务就绪超时（%v）", timeout)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := probeQuack(queryCtx, port, token)
		cancel()
		if err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}
