// Package web 提供 Lqs 的内置 Web 控制台：纯 Go 实现，单页资源由 go:embed 内嵌。
//
// Web 控制台是 QuackClient 的一层薄壳：浏览器提交 Quack 地址、token、文件根目录、
// SQL 与附件声明，服务端据此构造 client.QuackClient 执行只读查询并把结果回给表格渲染。
// 配置与查询历史持久化在 Web 壳层：历史只记录 SQL、执行摘要与附件 alias/type，
// 不保存 token、附件路径或数据源凭据。
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-tab/lqs/client"
	"github.com/go-tab/lqs/engine"
	"github.com/go-tab/lqs/internal/discovery"
	"github.com/go-tab/lqs/internal/service"
)

const maxRequestBody = 2 << 20 // 2 MiB，与查询请求体上限一致

// webBasePath 是 Web 控制台在整个服务中的路径前缀。同一主机/反代入口上会挂多个
// 项目，必须用前缀区分；项目内导航用 hash，服务器不需要 SPA history fallback。
const webBasePath = "/lqs"

// queryRequest 是浏览器提交的查询配置。字段直接映射 client.QuackClient 与 WorkerQueryRequest，
// 让「设置 DuckDB（Quack）地址的地方」与查询输入在同一个页面完成。
type queryRequest struct {
	URI             string                    `json:"uri"`
	Token           string                    `json:"token"`
	AllowedFileRoot []string                  `json:"allowed_file_roots"`
	SQL             string                    `json:"sql"`
	Attachments     []client.WorkerAttachment `json:"attachments"`
	MaxRows         int                       `json:"max_rows"`
	TimeoutMS       int                       `json:"timeout_ms"`
}

type queryResponse struct {
	OK    bool                      `json:"ok"`
	Data  *client.WorkerQueryResult `json:"data,omitempty"`
	Error string                    `json:"error,omitempty"`
}

type okResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type historyListResponse struct {
	OK    bool            `json:"ok"`
	Data  []HistoryRecord `json:"data"`
	Error string          `json:"error,omitempty"`
}

// webApp 把配置、查询服务与本地历史绑在一起，避免 Web 直接依赖某个引擎客户端。
type webApp struct {
	config          *ConfigStore
	query           *service.QueryService
	history         *HistoryStore
	historyErr      error
	embeddedPort    *int           // 内置 DuckDB 服务的实际端口（指针，daemon 就绪后实时更新）
	embeddedToken   string         // 内置 DuckDB 服务的 token
	embeddedCLIPath string         // 内置 DuckDB 引擎的 CLI 绝对路径，用于去重已被内置服务占用的 potential
	engineHandle    *engine.Handle // 内置引擎句柄，状态页只读快照的唯一来源
}

func newWebApp() *webApp {
	store, err := NewConfigStore()
	if err != nil {
		store = nil
	}
	history, historyErr := NewHistoryStore()
	return &webApp{
		config:     store,
		query:      service.New(nil),
		history:    history,
		historyErr: historyErr,
	}
}

// Handler 返回 Web 控制台与查询 API 的 http.Handler。
// 调用方负责只把该 handler 挂在回环地址上（默认 127.0.0.1:9080）。
func Handler() http.Handler {
	return newWebApp().router()
}

// HandlerWithEmbedded 返回带内置 DuckDB 服务信息的 handler。
// embeddedPort 是指针，daemon 就绪后会通过该指针更新实际端口，discover 实时读取。
// embeddedCLIPath 是内置引擎的 CLI 绝对路径，用于让 discover 跳过已被内置服务
// 占用的 potential 引擎（避免同一台引擎同时显示为「运行中」和「可启动」）。
func HandlerWithEmbedded(embeddedPort *int, token, embeddedCLIPath string, h *engine.Handle) http.Handler {
	app := newWebApp()
	app.embeddedPort = embeddedPort
	app.embeddedToken = token
	app.embeddedCLIPath = embeddedCLIPath
	app.engineHandle = h
	return app.router()
}

// HandlerWithStore 便于测试注入临时配置存储与自定义查询服务（引擎适配器）。
func HandlerWithStore(store *ConfigStore, query *service.QueryService) http.Handler {
	return newHandler(store, query, nil, errors.New("未注入历史存储"))
}

// newHandler 允许同时注入查询服务与历史存储，供测试与多实例场景使用。
func newHandler(store *ConfigStore, query *service.QueryService, history *HistoryStore, historyErr error) http.Handler {
	app := &webApp{
		config:     store,
		query:      query,
		history:    history,
		historyErr: historyErr,
	}
	return app.router()
}

func (a *webApp) router() http.Handler {
	if a.config == nil {
		// 配置目录不可用时用内存默认值，仍允许控制台运行；保存配置时会报错提示。
		a.config = &ConfigStore{path: filepath.Join(os.TempDir(), "lqs-config.json")}
	}
	if a.query == nil {
		a.query = service.New(nil)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(webBasePath+"/", serveStatic)
	mux.HandleFunc(webBasePath+"/api/config", configHandler(a.config))
	mux.HandleFunc(webBasePath+"/api/query", a.queryHandler)
	mux.HandleFunc(webBasePath+"/api/discover", a.discoverHandler)
	mux.HandleFunc(webBasePath+"/api/engine/status", a.engineStatusHandler)
	mux.HandleFunc(webBasePath+"/api/history", a.historyHandler)
	mux.HandleFunc(webBasePath+"/api/history/", a.historyHandler)
	return mux
}

// engineStatusHandler 只读返回内嵌引擎的状态快照（契约 §1 / §10.4）。
// 未启用内嵌引擎时返回 stopped 态与中性说明；不暴露 token、不含控制语义。
func (a *webApp) engineStatusHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if a.engineHandle == nil {
		_ = json.NewEncoder(w).Encode(engine.Status{
			State:     engine.StateStopped,
			LastError: "未启用内嵌引擎",
		})
		return
	}
	_ = json.NewEncoder(w).Encode(a.engineHandle.Status())
}

// serveStatic 托管 /lqs/ 下内嵌的前端构建产物。
// 前端用 hash 路由，服务器只需服务 index.html 与真实静态资源，不再做 SPA fallback。
// 未用 embed_frontend 标签构建时，staticFiles 为空，返回构建提示。
func serveStatic(w http.ResponseWriter, r *http.Request) {
	distFS, _ := fs.Sub(staticFiles, "static/dist")

	// 先读 index.html 判定前端产物是否存在；不存在则返回构建提示。
	indexContent, err := fs.ReadFile(distFS, "index.html")
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><title>Lqs</title></head>
<body style="font-family:sans-serif;padding:40px;max-width:600px;margin:0 auto">
<h1>Lqs Web 控制台</h1>
<p>前端产物未内嵌。请先构建前端再用 <code>embed_frontend</code> 标签编译：</p>
<pre>cd web &amp;&amp; npm install &amp;&amp; npm run build
cd .. &amp;&amp; CGO_ENABLED=0 go build -tags embed_frontend ./cmd/lqs</pre>
<p>或直接运行 <code>make web-build</code> 后重新构建。开发调试也可在 <code>web/</code> 下运行 <code>npm run dev</code>。</p>
</body></html>`))
		return
	}

	// /lqs/ 与 /lqs/index.html 返回入口页。
	rel := strings.TrimPrefix(r.URL.Path, webBasePath+"/")
	if rel == "" || rel == "/" || rel == "index.html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(indexContent)
		return
	}

	// 只服务真实存在的静态资源；未知路径返回 404，不再回退 index.html。
	if _, err := fs.Stat(distFS, rel); err != nil {
		http.NotFound(w, r)
		return
	}
	http.StripPrefix(webBasePath+"/", http.FileServer(http.FS(distFS))).ServeHTTP(w, r)
}

// configHandler 读写壳层持久化配置：GET 不回显 token 明文，POST 可更新或清除。
func configHandler(store *ConfigStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, store.view())
		case http.MethodPost:
			payload, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
			if err != nil || len(payload) > maxRequestBody {
				writeError(w, http.StatusBadRequest, "读取配置请求失败或过大")
				return
			}
			var update configUpdate
			if err := json.Unmarshal(payload, &update); err != nil {
				writeError(w, http.StatusBadRequest, "配置不是合法 JSON: "+err.Error())
				return
			}
			if err := store.apply(update); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, store.view())
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "仅支持 GET/POST", http.StatusMethodNotAllowed)
		}
	}
}

// queryHandler 执行查询。前端可带本次会话的临时配置；留空的字段回退到已保存配置，
// 这样「配置持久化在 Web 外壳」后，刷新页面无需重新输入地址与 token。
// 无论成功或失败，都会往本机 SQLite 写一条脱敏后的历史摘要。
func (a *webApp) queryHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "仅支持 POST", http.StatusMethodNotAllowed)
		return
	}

	payload, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取请求失败: "+err.Error())
		return
	}
	if len(payload) > maxRequestBody {
		writeError(w, http.StatusRequestEntityTooLarge, "请求体超过 2 MiB")
		return
	}

	var req queryRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求不是合法 JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.SQL) == "" {
		writeError(w, http.StatusBadRequest, "SQL 不能为空")
		return
	}

	// 解析连接配置：本次请求的临时值优先，留空回退到已保存配置。
	// Web 只负责配置来源，不构造具体引擎客户端——统一交给服务层。
	cfg := a.config.Load()
	if uri := strings.TrimSpace(req.URI); uri != "" {
		cfg.URI = uri
	}
	if req.Token != "" {
		cfg.Token = req.Token
	}
	if len(req.AllowedFileRoot) > 0 {
		cfg.AllowedFileRoots = req.AllowedFileRoot
	}
	if req.MaxRows > 0 {
		cfg.MaxRows = req.MaxRows
	}
	if req.TimeoutMS > 0 {
		cfg.TimeoutMS = req.TimeoutMS
	}

	started := time.Now()
	result, queryErr := a.query.Query(r.Context(), cfg, client.WorkerQueryRequest{
		SQL:         req.SQL,
		Attachments: req.Attachments,
	})
	durationMS := time.Since(started).Milliseconds()
	a.recordHistory(req.SQL, cfg, req.Attachments, result, queryErr, durationMS)

	if queryErr != nil {
		status := http.StatusBadGateway
		var workerErr *client.WorkerError
		if errors.As(queryErr, &workerErr) && workerErr.Status > 0 && workerErr.Status < 600 {
			status = workerErr.Status
		}
		writeError(w, status, queryErr.Error())
		return
	}

	writeJSON(w, http.StatusOK, queryResponse{OK: true, Data: result})
}

// discoverHandler 执行自动发现：扫描端口与路径，返回 DiscoveredServer 列表。
// 查询参数：
//   - ports: 逗号分隔的端口列表，如 "9495,9494"
//   - port_range: 端口范围，如 "9490-9500"
//   - scan_paths: 逗号分隔的扫描目录
//   - scan_depth: 路径扫描深度，默认 3
//   - timeout_ms: 单端口探测超时，默认 500
//   - token: 可选，用此 token 探测运行中服务器的版本
//
// 内置服务（lqs serve 自动启动的 daemon）的端口与 token 自动填入 KnownTokens，
// discover 结果中会直接返回该服务的连接信息，无需用户手动配置。
func (a *webApp) discoverHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "仅支持 GET", http.StatusMethodNotAllowed)
		return
	}

	opts := discovery.DefaultOptions()

	// 读取内置服务的实际端口（daemon 就绪后通过指针实时更新）
	actualPort := 0
	if a.embeddedPort != nil {
		actualPort = *a.embeddedPort
	}

	// 默认扫描端口：内置服务端口（若已知）优先，其次 9495、9494
	defaultPorts := []int{9495, 9494}
	if actualPort > 0 {
		defaultPorts = append([]int{actualPort}, defaultPorts...)
	}

	if raw := r.URL.Query().Get("ports"); raw != "" {
		opts.Ports = nil
		for _, p := range strings.Split(raw, ",") {
			if v, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
				opts.Ports = append(opts.Ports, v)
			}
		}
	} else {
		opts.Ports = defaultPorts
	}
	if raw := r.URL.Query().Get("port_range"); raw != "" {
		parts := strings.SplitN(raw, "-", 2)
		if len(parts) == 2 {
			start, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			end, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err1 == nil && err2 == nil {
				opts.PortRange = [2]int{start, end}
			}
		}
	}
	if raw := r.URL.Query().Get("scan_paths"); raw != "" {
		opts.ScanPaths = nil
		for _, p := range strings.Split(raw, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				opts.ScanPaths = append(opts.ScanPaths, p)
			}
		}
	}
	if raw := r.URL.Query().Get("scan_depth"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			opts.ScanDepth = v
		}
	}
	if raw := r.URL.Query().Get("timeout_ms"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			opts.Timeout = time.Duration(v) * time.Millisecond
		}
	}
	if raw := r.URL.Query().Get("token"); raw != "" {
		opts.Token = raw
	}

	// 内置服务的 token：优先用 lqs serve 传入的，其次 env LQS_QUACK_TOKEN，最后默认值
	knownTokens := make(map[int]string)
	if actualPort > 0 && a.embeddedToken != "" {
		knownTokens[actualPort] = a.embeddedToken
	} else {
		embeddedToken := strings.TrimSpace(os.Getenv("LQS_QUACK_TOKEN"))
		if embeddedToken == "" {
			embeddedToken = "lqs-quack-token"
		}
		knownTokens[9495] = embeddedToken
	}
	opts.KnownTokens = knownTokens

	results, err := discovery.Discover(r.Context(), opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "发现失败: "+err.Error())
		return
	}

	// 去重：内置服务已运行时，跳过与内置引擎 CLI 路径相同的 potential，
	// 避免同一台引擎同时显示为「运行中」和「可启动」。
	if actualPort > 0 && a.embeddedCLIPath != "" {
		filtered := results[:0]
		for _, s := range results {
			if s.Type == discovery.ServerPotential && s.CLIPath == a.embeddedCLIPath {
				continue
			}
			filtered = append(filtered, s)
		}
		results = filtered
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"servers": results,
	})
}

func (a *webApp) recordHistory(sqlText string, cfg Config, attachments []client.WorkerAttachment, result *client.WorkerQueryResult, queryErr error, durationMS int64) {
	if a.history == nil {
		return
	}
	rowCount, truncated := 0, false
	if result != nil {
		rowCount = result.RowCount
		truncated = result.Truncated
	}
	errorText := ""
	if queryErr != nil {
		errorText = queryErr.Error()
	}
	// 历史写失败不能影响查询结果；用独立 context，避免请求取消时丢掉已执行的记录。
	if err := a.history.Add(context.Background(), redactForHistory(sqlText, cfg, attachments), summarizeAttachments(attachments),
		queryErr == nil, rowCount, truncated, durationMS, redactForHistory(errorText, cfg, attachments)); err != nil {
		fmt.Fprintf(os.Stderr, "写入查询历史失败: %v\n", err)
	}
}

// historyHandler 提供 GET 列表、DELETE 单条与 DELETE 全部。
func (a *webApp) historyHandler(w http.ResponseWriter, r *http.Request) {
	if a.history == nil {
		message := "查询历史不可用"
		if a.historyErr != nil {
			message += ": " + a.historyErr.Error()
		}
		writeError(w, http.StatusServiceUnavailable, message)
		return
	}

	switch r.Method {
	case http.MethodGet:
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value <= 0 {
				writeError(w, http.StatusBadRequest, "limit 必须是正整数")
				return
			}
			if value > 500 {
				value = 500
			}
			limit = value
		}
		records, err := a.history.List(r.Context(), limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "读取查询历史失败: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, historyListResponse{OK: true, Data: records})
	case http.MethodDelete:
		tail := strings.Trim(strings.TrimPrefix(r.URL.Path, webBasePath+"/api/history"), "/")
		if tail == "" {
			if err := a.history.Clear(r.Context()); err != nil {
				writeError(w, http.StatusInternalServerError, "清空查询历史失败: "+err.Error())
				return
			}
			writeJSON(w, http.StatusOK, okResponse{OK: true})
			return
		}
		if strings.Contains(tail, "/") {
			http.NotFound(w, r)
			return
		}
		id, err := strconv.ParseInt(tail, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "历史 ID 不合法")
			return
		}
		if err := a.history.Delete(r.Context(), id); err != nil {
			writeError(w, http.StatusInternalServerError, "删除查询历史失败: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, okResponse{OK: true})
	default:
		w.Header().Set("Allow", "GET, DELETE")
		http.Error(w, "仅支持 GET/DELETE", http.StatusMethodNotAllowed)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, queryResponse{OK: false, Error: message})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// NewServer 构造只监听本机的 HTTP 服务，便于 CLI 与测试共用。
func NewServer(addr string) *http.Server {
	app := newWebApp()
	server := &http.Server{
		Addr:              addr,
		Handler:           app.router(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	if app.history != nil {
		server.RegisterOnShutdown(func() { _ = app.history.Close() })
	}
	return server
}
