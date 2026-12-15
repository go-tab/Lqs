// Command lqs 是 Lqs 的唯一可安装入口：go install github.com/go-tab/lqs/cmd/lqs@latest。
//
// 子命令：
//
//	lqs serve                  启动内置 Web 控制台（默认，省略子命令时同此）
//	lqs query -f query.sql     按已保存配置执行只读 SQL
//	lqs daemon                 启动并守护 DuckDB Quack 服务（端口 9495）
//	lqs version                打印版本
//
// 三种形态（库 / CLI / Web）共用 internal/service 查询服务。纯 Go、CGO_ENABLED=0。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-tab/lqs/client"
	"github.com/go-tab/lqs/engine"
	"github.com/go-tab/lqs/internal/daemon"
	"github.com/go-tab/lqs/internal/discovery"
	"github.com/go-tab/lqs/internal/service"
	"github.com/go-tab/lqs/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		runServe(nil)
		return
	}
	switch os.Args[1] {
	case "serve":
		runServe(os.Args[2:])
	case "query":
		runQuery(os.Args[2:])
	case "daemon":
		runDaemon(os.Args[2:])
	case "discover":
		runDiscover(os.Args[2:])
	case "version":
		runVersion()
	case "help", "-h", "--help":
		usage()
	default:
		// 省略子命令但直接传 -addr 时兼容旧行为（默认 serve）。
		if strings.HasPrefix(os.Args[1], "-") {
			runServe(os.Args[1:])
			return
		}
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `用法：
  lqs serve [-addr 127.0.0.1:9080] [-p 9495] [-pmax 9495] [-no-daemon]
                                     启动 Web 控制台（默认）
  lqs query -f query.sql             执行 SQL（配置取已保存值）
  lqs query -sql "SELECT 1"          执行内联 SQL
  lqs daemon [-token TOKEN] [-p 9495] [-pmax 9495]
                                     启动并守护 DuckDB Quack 服务
  lqs discover [-p 9495]             自动发现本机 DuckDB Quack 服务器
  lqs version                        打印版本`)
}

// serveBundleDirs 返回 serve 形态的 tarball 搜索目录：当前目录与可执行文件目录。
func serveBundleDirs() []string {
	dirs := []string{"."}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	return dirs
}

func runServe(args []string) {
	flags := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := flags.String("addr", "127.0.0.1:9080", "Web 控制台监听地址（仅本机）")
	noDaemon := flags.Bool("no-daemon", false, "不自动启动内置 DuckDB daemon")
	port := flags.Int("p", 9495, "内嵌引擎起始端口（多套系统时各自指定，互不重叠）")
	portMax := flags.Int("pmax", 0, "内嵌引擎端口上限，0 表示 p+100；pmax==p 即固定端口")
	_ = flags.Parse(args)
	maxPort := *port + 100
	if *portMax > 0 {
		maxPort = *portMax
	}

	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		log.Fatalf("监听地址不合法 %q: %v", *addr, err)
	}
	if host != "" && host != "127.0.0.1" && host != "localhost" && host != "::1" {
		log.Fatalf("Web 控制台只允许监听本机回环地址，收到 %q", host)
	}

	// 主上下文：收到 SIGINT/SIGTERM 时同时停止 daemon 和 web server
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Printf("lqs serve: 收到退出信号，正在关闭...")
		cancel()
	}()

	// 自动启动内置 DuckDB 引擎（除非显式禁用）：走公开的 engine 门面，
	// 除已解压的 lqs.env 外，也支持随包 tarball 的运行时解压（契约第 10、11 节）。
	// 端口从 9495 开始，被占用时自动递增；实际端口在就绪回调里写入 *embeddedPort。
	embeddedPort := new(int) // 指针，引擎就绪后实时更新
	embeddedToken := strings.TrimSpace(os.Getenv("LQS_QUACK_TOKEN"))
	if embeddedToken == "" {
		embeddedToken = engine.DefaultToken
	}
	var embeddedCLIPath string
	var engineHandle *engine.Handle

	if !*noDaemon {
		h, err := engine.Start(ctx, engine.Options{
			BundleDirs: serveBundleDirs(),
			Port:       *port,
			PortMax:    *portMax,
			OnReady: func(uri, token string) {
				if _, portStr, splitErr := net.SplitHostPort(strings.TrimPrefix(uri, "quack://")); splitErr == nil {
					if port, convErr := strconv.Atoi(portStr); convErr == nil {
						*embeddedPort = port
					}
				}
				log.Printf("lqs serve: 内置 DuckDB 已就绪，端口 %d，token 自动管理", *embeddedPort)
			},
		})
		if err != nil {
			log.Printf("lqs serve: 内置引擎启动失败（不影响 Web 控制台）: %v", err)
		}
		if h != nil {
			engineHandle = h
			embeddedCLIPath = h.CLIPath()
			embeddedToken = h.Token()
		} else if err == nil {
			log.Printf("lqs serve: 未发现可用分析引擎，跳过内置 DuckDB")
		}
	}

	// 构造带内置服务信息的 handler；embeddedPort 指针让 discover 实时读取实际端口
	var handler http.Handler
	if !*noDaemon {
		handler = web.HandlerWithEmbedded(embeddedPort, embeddedToken, embeddedCLIPath, engineHandle)
	} else {
		handler = web.Handler()
	}

	server := &http.Server{
		Addr:    *addr,
		Handler: handler,
	}

	fmt.Fprintf(os.Stderr, "Lqs Web 控制台：http://%s/lqs/\n", *addr)
	if !*noDaemon {
		fmt.Fprintf(os.Stderr, "内置 DuckDB：自动启动中（端口 %d 起，上限 %d）\n", *port, maxPort)
	}

	// 优雅关闭：ctx 取消时关闭 server
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Web 服务停止: %v", err)
	}
}

func runQuery(args []string) {
	flags := flag.NewFlagSet("query", flag.ExitOnError)
	file := flags.String("f", "", "SQL 文件路径")
	inline := flags.String("sql", "", "内联 SQL")
	uri := flags.String("uri", "", "覆盖已保存的 Quack 地址")
	token := flags.String("token", "", "覆盖已保存的 token")
	maxRows := flags.Int("max-rows", 0, "最大返回行数")
	timeoutMS := flags.Int("timeout-ms", 0, "超时（毫秒）")
	_ = flags.Parse(args)

	sqlText := strings.TrimSpace(*inline)
	if *file != "" {
		content, err := os.ReadFile(*file)
		if err != nil {
			log.Fatalf("读取 SQL 文件失败: %v", err)
		}
		sqlText = strings.TrimSpace(string(content))
	}
	if sqlText == "" {
		log.Fatal("请用 -f 或 -sql 提供 SQL")
	}

	store, err := web.NewConfigStore()
	if err != nil {
		log.Fatalf("读取已保存配置失败（请先用 Web 控制台保存设置）: %v", err)
	}
	cfg := store.Load()
	if *uri != "" {
		cfg.URI = *uri
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *maxRows > 0 {
		cfg.MaxRows = *maxRows
	}
	if *timeoutMS > 0 {
		cfg.TimeoutMS = *timeoutMS
	}

	result, err := service.New(nil).Query(context.Background(), cfg, client.WorkerQueryRequest{SQL: sqlText})
	if err != nil {
		log.Fatalf("查询失败: %v", err)
	}
	output := client.AdaptWorkerResult(result)
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(output); err != nil {
		log.Fatalf("输出结果失败: %v", err)
	}
}

func runVersion() {
	version := "dev"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
	fmt.Printf("lqs %s\n", version)
}

// runDaemon 启动并守护 DuckDB Quack 服务。
// token 优先取 -token 标志，其次取环境变量 LQS_QUACK_TOKEN；为空时使用默认 token（开箱即用）。
// 后续版本将引入 token 管理与 RBAC。
func runDaemon(args []string) {
	flags := flag.NewFlagSet("daemon", flag.ExitOnError)
	token := flags.String("token", "", "Quack 认证 token（默认取环境变量 LQS_QUACK_TOKEN，再否则用内置默认）")
	port := flags.Int("p", 0, "Quack 起始监听端口（默认 9495）")
	portMax := flags.Int("pmax", 0, "端口上限，0 表示 p+100；pmax==p 即固定端口")
	_ = flags.Parse(args)

	resolved := strings.TrimSpace(*token)
	if resolved == "" {
		resolved = strings.TrimSpace(os.Getenv("LQS_QUACK_TOKEN"))
	}
	// 为空时 daemon.Run 内部使用默认 token，无需在此 fail-closed

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 优雅关闭：收到 SIGINT/SIGTERM 时取消上下文。
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Printf("lqs daemon: 收到退出信号，正在关闭...")
		cancel()
	}()

	if err := daemon.Run(ctx, daemon.Config{
		Token:   resolved,
		Port:    *port,
		PortMax: *portMax,
	}); err != nil {
		log.Fatalf("lqs daemon: %v", err)
	}
}

// runDiscover 执行自动发现并以 JSON 输出发现的服务器列表。
// 内嵌服务（9495）的 token 会自动填入，外部发现的服务器 token 为空。
func runDiscover(args []string) {
	flags := flag.NewFlagSet("discover", flag.ExitOnError)
	ports := flags.String("ports", "", "逗号分隔的端口列表（默认 9495,9494）")
	portRange := flags.String("port-range", "", "端口范围，如 9490-9500")
	scanPaths := flags.String("scan-paths", "", "逗号分隔的扫描目录（默认当前目录与可执行目录）")
	scanDepth := flags.Int("scan-depth", 3, "路径扫描深度")
	timeoutMS := flags.Int("timeout-ms", 500, "单端口探测超时（毫秒）")
	token := flags.String("token", "", "可选 token，用于探测运行中服务器的版本")
	knownPort := flags.Int("p", 9495, "内嵌服务端口，用于自动填入该端口的 token")
	_ = flags.Parse(args)

	opts := discovery.DefaultOptions()
	if *ports != "" {
		opts.Ports = nil
		for _, p := range strings.Split(*ports, ",") {
			if v, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
				opts.Ports = append(opts.Ports, v)
			}
		}
	}
	if *portRange != "" {
		parts := strings.SplitN(*portRange, "-", 2)
		if len(parts) == 2 {
			start, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			end, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err1 == nil && err2 == nil {
				opts.PortRange = [2]int{start, end}
			}
		}
	}
	if *scanPaths != "" {
		opts.ScanPaths = nil
		for _, p := range strings.Split(*scanPaths, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				opts.ScanPaths = append(opts.ScanPaths, p)
			}
		}
	}
	opts.ScanDepth = *scanDepth
	opts.Timeout = time.Duration(*timeoutMS) * time.Millisecond
	opts.Token = *token

	// 内嵌服务端口 9495 的 token：与 daemon 一致（env LQS_QUACK_TOKEN 或默认值）
	embeddedToken := strings.TrimSpace(os.Getenv("LQS_QUACK_TOKEN"))
	if embeddedToken == "" {
		embeddedToken = "lqs-quack-token"
	}
	opts.KnownTokens = map[int]string{*knownPort: embeddedToken}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	results, err := discovery.Discover(ctx, opts)
	if err != nil {
		log.Fatalf("发现失败: %v", err)
	}

	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(results); err != nil {
		log.Fatalf("输出失败: %v", err)
	}

	// 概要统计
	running, potential := 0, 0
	for _, r := range results {
		switch r.Type {
		case discovery.ServerRunning:
			running++
		case discovery.ServerPotential:
			potential++
		}
	}
	fmt.Fprintf(os.Stderr, "\n发现 %d 台服务器（运行中 %d，可启动 %d）\n", len(results), running, potential)
}
