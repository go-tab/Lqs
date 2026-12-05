package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultWorkerTimeout = 30 * time.Second

// WorkerAttachment 暴露 worker 查询需要的字段：本地文件附件用 path/sheet/range/header，
// 跨源附件用 dsn/user/password/query；密码由调用方负责不写入日志与 prompt。
type WorkerAttachment struct {
	Alias       string `json:"alias"`
	Type        string `json:"type"`
	Path        string `json:"path,omitempty"`
	DSN         string `json:"dsn,omitempty"`
	User        string `json:"user,omitempty"`
	Password    string `json:"password,omitempty"`
	Query       string `json:"query,omitempty"`
	Sheet       string `json:"sheet,omitempty"`
	Range       string `json:"range,omitempty"`
	Header      bool   `json:"header,omitempty"`
	Materialize bool   `json:"materialize,omitempty"`
}

// WorkerQueryRequest 是 POST /v1/query 的请求体（字段与 engine.QueryRequest 对齐）。
type WorkerQueryRequest struct {
	SQL         string             `json:"sql"`
	Attachments []WorkerAttachment `json:"attachments,omitempty"`
	MaxRows     int                `json:"max_rows,omitempty"`
	TimeoutMS   int                `json:"timeout_ms,omitempty"`
}

// WorkerQueryResult 是 worker /v1/query 响应里的 data 部分。
type WorkerQueryResult struct {
	Columns    []string         `json:"columns"`
	Rows       []map[string]any `json:"rows"`
	RowCount   int              `json:"row_count"`
	Truncated  bool             `json:"truncated"`
	DurationMS int64            `json:"duration_ms"`
}

// WorkerError 保留 worker 的 HTTP 状态码与错误信息，便于上层区分「危险 SQL 被拒」与故障。
type WorkerError struct {
	Status  int
	Code    int
	Message string
}

func (e *WorkerError) Error() string {
	return fmt.Sprintf("worker 返回 HTTP %d（code=%d）：%s", e.Status, e.Code, e.Message)
}

type workerEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// Worker 是宿主侧只读查询能力的统一抽象。HTTP 客户端与独立 DuckDB CLI 的
// Quack 客户端都实现它，调用方不绑定具体传输方式。
type Worker interface {
	Query(ctx context.Context, req WorkerQueryRequest) (*WorkerQueryResult, error)
}

// Client 是纯 Go 的 /v1/query HTTP 客户端，宿主程序零 CGO 也能使用。
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

var _ Worker = (*Client)(nil)

// Query 把只读 SQL 与附件发给现有 worker；worker 的 SQL 守卫负责拒绝危险语句。
func (c *Client) Query(ctx context.Context, req WorkerQueryRequest) (*WorkerQueryResult, error) {
	base := strings.TrimSpace(c.BaseURL)
	target, err := validateWorkerURL(base)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("编码 worker 请求: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		strings.TrimRight(target, "/")+"/v1/query",
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if token := strings.TrimSpace(c.Token); token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultWorkerTimeout}
	}
	response, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("请求 worker: %w", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 worker 响应: %w", err)
	}

	var envelope workerEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, fmt.Errorf("worker 响应不是合法 JSON: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || envelope.Code != 0 {
		message := envelope.Message
		if message == "" {
			message = strings.TrimSpace(string(payload))
		}
		return nil, &WorkerError{Status: response.StatusCode, Code: envelope.Code, Message: message}
	}
	if len(envelope.Data) == 0 {
		return nil, errors.New("worker 响应缺少 data")
	}

	var result WorkerQueryResult
	if err := json.Unmarshal(envelope.Data, &result); err != nil {
		return nil, fmt.Errorf("解析 worker data: %w", err)
	}
	if result.Columns == nil {
		result.Columns = []string{}
	}
	if result.Rows == nil {
		result.Rows = []map[string]any{}
	}
	return &result, nil
}

// validateWorkerURL 只允许本机分析 worker：它是内部服务，不对公网暴露，
// 也避免调用方把任意 URL（含云元数据地址）传进来形成 SSRF。
func validateWorkerURL(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("worker 地址不能为空")
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("worker 地址不合法：%q", raw)
	}
	hostname := parsed.Hostname()
	if hostname != "127.0.0.1" && hostname != "localhost" && hostname != "::1" {
		return "", fmt.Errorf("worker 只允许本机地址，收到 %q", hostname)
	}
	return parsed.String(), nil
}
