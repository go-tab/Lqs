package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-tab/lqs/client"
)

// 资源告警阈值（只记录事件，不改变探活与重启判定）。4GB 限额下取 RSS 1.5 倍、临时目录 95%。
const (
	limitAlertRSS  = 6_000_000_000
	limitAlertTemp = 3_800_000_000
)

// DefaultLimits 返回默认定死的限额（契约 7.2.1），供启动设置与状态快照回显共用。
func DefaultLimits() (memory, temp string, threads int) {
	threads = runtime.NumCPU()
	if threads > defaultMaxThreads {
		threads = defaultMaxThreads
	}
	return defaultMemoryLimit, defaultMaxTempDirSize, threads
}

// Metrics 是一次只读采集的引擎运行指标，供状态页展示，不落盘。
type Metrics struct {
	RSSBytes          int64
	EngineMemoryBytes int64
	TempBytes         int64
	MemoryLimit       string
	MaxTempDirSize    string
	Threads           int
	ActiveConnections int64 // quack_server_list() 本端口的活动连接数（只读观测）
	MaxConnections    int64 // quack_server_max_connections 实际生效值
	At                time.Time
}

// collectMetrics 采集引擎内与进程外两类指标；单项失败不阻断其余采集。
func collectMetrics(ctx context.Context, port int, token string, pid int) (Metrics, error) {
	m := Metrics{
		MemoryLimit:    defaultMemoryLimit,
		MaxTempDirSize: defaultMaxTempDirSize,
		Threads:        defaultMaxThreads,
		RSSBytes:       processRSS(pid),
		At:             time.Now(),
	}
	var errs []string
	if v, err := queryScalar(ctx, port, token,
		"SELECT coalesce(sum(memory_usage_bytes), 0) FROM duckdb_memory()"); err == nil {
		m.EngineMemoryBytes = v
	} else {
		errs = append(errs, err.Error())
	}
	if v, err := queryScalar(ctx, port, token,
		"SELECT coalesce(sum(size), 0) FROM duckdb_temporary_files()"); err == nil {
		m.TempBytes = v
	} else {
		errs = append(errs, err.Error())
	}
	// duckdb_temporary_files() 官方定位为调试用途，磁盘占用以目录实际大小兜底。
	if cwd, err := os.Getwd(); err == nil {
		if d := dirSize(filepath.Join(cwd, ".tmp")); d > m.TempBytes {
			m.TempBytes = d
		}
	}
	if settings, err := querySettings(ctx, port, token); err == nil {
		if s := settings["memory_limit"]; s != "" {
			m.MemoryLimit = s
		}
		if s := settings["max_temp_directory_size"]; s != "" {
			m.MaxTempDirSize = s
		}
		if n, err := strconv.Atoi(settings["threads"]); err == nil {
			m.Threads = n
		}
		if n, err := strconv.ParseInt(settings["quack_server_max_connections"], 10, 64); err == nil {
			m.MaxConnections = n
		}
	} else {
		errs = append(errs, err.Error())
	}
	// Quack 无客户端连接池；只观察服务端会话数，不改变任何连接设置。
	if v, err := queryScalar(ctx, port, token,
		fmt.Sprintf("SELECT coalesce(sum(active_connections), 0) FROM quack_server_list() WHERE port = %d", port)); err == nil {
		m.ActiveConnections = v
	} else {
		errs = append(errs, err.Error())
	}
	if len(errs) > 0 {
		return m, fmt.Errorf("指标采集部分失败: %s", strings.Join(errs, "; "))
	}
	return m, nil
}

func quackClient(port int, token string) *client.QuackClient {
	return &client.QuackClient{
		URI:   fmt.Sprintf("quack://127.0.0.1:%d", port),
		Token: token,
	}
}

// queryScalar 执行一条只读查询并返回首行首个值。
func queryScalar(ctx context.Context, port int, token, sql string) (int64, error) {
	res, err := quackClient(port, token).Query(ctx, client.WorkerQueryRequest{SQL: sql, MaxRows: 1})
	if err != nil {
		return 0, err
	}
	if len(res.Rows) == 0 {
		return 0, fmt.Errorf("空结果: %s", sql)
	}
	for _, v := range res.Rows[0] {
		return asInt64(v), nil
	}
	return 0, fmt.Errorf("无返回列: %s", sql)
}

func querySettings(ctx context.Context, port int, token string) (map[string]string, error) {
	res, err := quackClient(port, token).Query(ctx, client.WorkerQueryRequest{
		SQL:     "SELECT name, value FROM duckdb_settings() WHERE name IN ('memory_limit', 'max_temp_directory_size', 'threads', 'quack_server_max_connections')",
		MaxRows: 10,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(res.Rows))
	for _, row := range res.Rows {
		out[fmt.Sprint(row["name"])] = fmt.Sprint(row["value"])
	}
	return out, nil
}

func asInt64(v interface{}) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case float32:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	default:
		return 0
	}
}

// processRSS 读取引擎进程常驻内存（字节）；不支持的平台返回 0。
func processRSS(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	switch runtime.GOOS {
	case "linux":
		data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
		if err != nil {
			return 0
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					kb, err := strconv.ParseInt(fields[1], 10, 64)
					if err == nil {
						return kb * 1024
					}
				}
			}
		}
	case "darwin":
		out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "rss=").Output()
		if err == nil {
			kb, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
			if err == nil {
				return kb * 1024
			}
		}
	}
	return 0
}

// dirSize 汇总目录下普通文件字节数。
func dirSize(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
