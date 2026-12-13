package client

import (
	"context"
	"fmt"
)

// WorkerAttachment 描述一条只读查询用到的附件：本地文件用 path/sheet/range/header。
// Quack 客户端只支持 xlsx / parquet；跨源附件（dsn/query 等）不属于本客户端契约。
type WorkerAttachment struct {
	Alias  string `json:"alias"`
	Type   string `json:"type"`
	Path   string `json:"path,omitempty"`
	Sheet  string `json:"sheet,omitempty"`
	Range  string `json:"range,omitempty"`
	Header bool   `json:"header,omitempty"`
}

// WorkerQueryRequest 是 Quack 客户端的查询请求。
type WorkerQueryRequest struct {
	SQL         string             `json:"sql"`
	Attachments []WorkerAttachment `json:"attachments,omitempty"`
	MaxRows     int                `json:"max_rows,omitempty"`
	TimeoutMS   int                `json:"timeout_ms,omitempty"`
}

// WorkerQueryResult 是只读查询的结果。
type WorkerQueryResult struct {
	Columns    []string         `json:"columns"`
	Rows       []map[string]any `json:"rows"`
	RowCount   int              `json:"row_count"`
	Truncated  bool             `json:"truncated"`
	DurationMS int64            `json:"duration_ms"`
}

// WorkerError 携带错误分类信息，便于上层区分「危险 SQL 被拒」与引擎故障。
type WorkerError struct {
	Status  int
	Code    int
	Message string
}

func (e *WorkerError) Error() string {
	return fmt.Sprintf("分析查询失败（status=%d, code=%d）：%s", e.Status, e.Code, e.Message)
}

// Worker 是宿主侧只读查询能力的统一抽象；当前只由 QuackClient 实现。
type Worker interface {
	Query(ctx context.Context, req WorkerQueryRequest) (*WorkerQueryResult, error)
}
