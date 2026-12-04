package client

import (
	"encoding/json"
	"time"
)

// ResultColumn 与 go-tab backend/mount.ResultColumn 的字段契约一致。
type ResultColumn struct {
	Field string `json:"field"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// QueryResult 与 go-tab backend/mount.QueryResult 对齐：只有 columns / rows / truncated，
// 不带 worker 私有的 row_count / duration_ms，前端表格组件可以直接消费。
type QueryResult struct {
	Columns   []ResultColumn   `json:"columns"`
	Rows      []map[string]any `json:"rows"`
	Truncated bool             `json:"truncated"`
}

// AdaptWorkerResult 把 worker 的 string[] 列转成带 field/title/type 的列描述。
// 列名来自 DuckDB read_xlsx 的表头，标题与字段名一致，不再依赖显式抽取 schema。
func AdaptWorkerResult(raw *WorkerQueryResult) *QueryResult {
	if raw == nil {
		return &QueryResult{Columns: []ResultColumn{}, Rows: []map[string]any{}}
	}
	result := &QueryResult{
		Columns:   make([]ResultColumn, 0, len(raw.Columns)),
		Rows:      raw.Rows,
		Truncated: raw.Truncated,
	}
	if result.Rows == nil {
		result.Rows = []map[string]any{}
	}
	for _, name := range raw.Columns {
		result.Columns = append(result.Columns, ResultColumn{
			Field: name,
			Title: name,
			Type:  inferColumnType(raw.Rows, name),
		})
	}
	return result
}

// inferColumnType 用第一行的实际值推断类型；取值与 go-tab 的 resultColumnType 一致。
func inferColumnType(rows []map[string]any, field string) string {
	for _, row := range rows {
		value, exists := row[field]
		if !exists || value == nil {
			continue
		}
		return jsonValueType(value)
	}
	return "text"
}

func jsonValueType(value any) string {
	switch value.(type) {
	case float64, float32, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, json.Number:
		return "number"
	case bool:
		return "boolean"
	case time.Time:
		return "datetime"
	default:
		return "text"
	}
}
