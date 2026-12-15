package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Quack 服务的 / 自描述端点无需 token 即可识别（契约 7.3.1）。
const quackEndpointMarker = "DuckDB Quack RPC endpoint"

// instanceState 是单例锁目录内记录的运行状态，属内部实现，非契约。
type instanceState struct {
	OwnerPID  int    `json:"owner_pid"`
	EnginePID int    `json:"engine_pid"`
	Port      int    `json:"port"`
	CLI       string `json:"cli"`
}

// instanceLock 是跨进程单例锁：目录即锁，目录内 state.json 记录属主与引擎进程，
// 供主进程被强杀后识别并回收本实例遗留的引擎。
type instanceLock struct {
	dir string
}

// instanceLockPath 便于测试注入；正式运行固定在临时目录，不写死绝对路径。
var instanceLockPath = func() string {
	return filepath.Join(os.TempDir(), "lqs-embedded-engine.lock")
}

// acquireInstance 取单例锁；返回锁句柄与上次非正常退出遗留的状态（若有）。
// 属主仍存活时直接拒绝，不递增端口、不拉起第二个引擎。
func acquireInstance() (*instanceLock, *instanceState, error) {
	l := &instanceLock{dir: instanceLockPath()}
	var previous *instanceState
	for attempt := 0; attempt < 3; attempt++ {
		err := os.Mkdir(l.dir, 0700)
		if err == nil {
			if err := l.save(instanceState{OwnerPID: os.Getpid()}); err != nil {
				_ = os.RemoveAll(l.dir)
				return nil, nil, err
			}
			return l, previous, nil
		}
		if !os.IsExist(err) {
			return nil, nil, fmt.Errorf("创建内嵌引擎单例锁失败: %w", err)
		}
		st, readErr := l.read()
		if readErr == nil && st.OwnerPID > 0 && processAlive(st.OwnerPID) {
			return nil, nil, fmt.Errorf("已有内嵌引擎守护在运行（PID %d），拒绝启动第二个引擎", st.OwnerPID)
		}
		if readErr == nil {
			previous = &st
		}
		if err := os.RemoveAll(l.dir); err != nil {
			return nil, nil, fmt.Errorf("清理残留单例锁失败: %w", err)
		}
	}
	return nil, nil, errors.New("内嵌引擎单例锁竞争失败")
}

func (l *instanceLock) save(st instanceState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := filepath.Join(l.dir, "state.json.tmp")
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(l.dir, "state.json"))
}

func (l *instanceLock) read() (instanceState, error) {
	var st instanceState
	data, err := os.ReadFile(filepath.Join(l.dir, "state.json"))
	if err != nil {
		return st, err
	}
	err = json.Unmarshal(data, &st)
	return st, err
}

func (l *instanceLock) release() { _ = os.RemoveAll(l.dir) }

// selectPort 按契约 7.3.1 选端口：普通 TCP 占用则递增；遇到 Quack 服务时
// 只回收本实例遗留，其余一律拒绝，避免并排出第二个分析服务。
func selectPort(ctx context.Context, cfg Config, start, max int, previous *instanceState) (int, error) {
	for p := start; p <= max; p++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			_ = ln.Close()
			return p, nil
		}
		if !isQuackEndpoint(ctx, p) {
			continue
		}
		if previous != nil && previous.Port == p && previous.EnginePID > 0 && processAlive(previous.EnginePID) {
			if err := killProcessGroup(previous.EnginePID); err != nil {
				cfg.logf("lqs daemon: 回收遗留引擎进程组 %d 失败: %v", previous.EnginePID, err)
			}
			if !waitPortFree(ctx, p) {
				return 0, fmt.Errorf("端口 %d 上的遗留引擎未能终止", p)
			}
			notifyEvent(cfg, "orphan_reclaimed", fmt.Sprintf("回收本实例遗留引擎（PID %d，端口 %d）", previous.EnginePID, p))
			return p, nil
		}
		notifyEvent(cfg, "foreign_service", fmt.Sprintf("端口 %d 上已有无法确认归属的 Quack 服务，拒绝启动", p))
		return 0, fmt.Errorf("端口 %d 上已有无法确认归属的 Quack 服务，拒绝启动第二个分析引擎", p)
	}
	return 0, fmt.Errorf("端口 %d-%d 均被占用", start, max)
}

// isQuackEndpoint 用无需 token 的 GET / 判定端口上是否已有 Quack 服务。
func isQuackEndpoint(ctx context.Context, port int) bool {
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet,
		fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Transport: transport, Timeout: time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return strings.Contains(string(body), quackEndpointMarker)
}

// waitPortFree 等待端口被释放，至多 3 秒。
func waitPortFree(ctx context.Context, port int) bool {
	deadline := time.Now().Add(3 * time.Second)
	for {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			_ = ln.Close()
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}
