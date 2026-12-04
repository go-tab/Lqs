package engine

import "github.com/go-tab/lqs/internal/sqlguard"

// IsReadOnlySQL 与 sqlguard.IsReadOnlySQL 保持同一行为；这里保留薄封装，
// 让现有 engine 调用方无需改动。
func IsReadOnlySQL(sqlText string) bool {
	return sqlguard.IsReadOnlySQL(sqlText)
}
