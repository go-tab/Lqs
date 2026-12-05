// Package sqlguard 提供纯 Go 的只读 SQL 守卫，供 CGO worker 与零 CGO 客户端共用。
package sqlguard

import (
	"regexp"
	"strings"
)

var (
	forbiddenSQLWords = regexp.MustCompile(`(?i)\b(COPY|EXPORT|IMPORT|PRAGMA|CALL|CREATE|DROP|ALTER|INSERT|UPDATE|DELETE|TRUNCATE|SET|RESET|CHECKPOINT|VACUUM|FORCE|EXECUTE|INSTALL)\b`)
	forbiddenSQLFuncs = regexp.MustCompile(`(?i)\b(read_csv|read_csv_auto|read_parquet|parquet_scan|read_json|read_json_auto|json_scan|read_xlsx|read_xls|read_text|read_blob|glob|sqlite_scan|postgres_scan|mysql_scan|httpfs)\b`)
)

// IsReadOnlySQL 校验 SQL 不含写操作与直接文件读取。
// 调用方是可信的数据开发，允许 LOAD / ATTACH / DETACH 与 SELECT 组成多语句，
// 以便直接使用数据库扩展接入数据源。
func IsReadOnlySQL(sqlText string) bool {
	clean := strings.TrimSpace(stripSQLNoise(sqlText))
	if clean == "" {
		return false
	}

	words := strings.Fields(clean)
	if len(words) == 0 {
		return false
	}
	first := strings.ToUpper(words[0])
	if first != "SELECT" && first != "WITH" && first != "LOAD" && first != "ATTACH" && first != "DETACH" {
		return false
	}
	if forbiddenSQLWords.MatchString(clean) {
		return false
	}
	if forbiddenSQLFuncs.MatchString(clean) {
		return false
	}
	return true
}

// stripSQLNoise removes comments and the contents of quoted strings so keyword checks
// do not accidentally inspect user data.
func stripSQLNoise(sqlText string) string {
	var b strings.Builder
	b.Grow(len(sqlText))

	for i := 0; i < len(sqlText); i++ {
		c := sqlText[i]

		if c == '\'' || c == '"' || c == '`' {
			quote := c
			b.WriteByte(' ')
			for i++; i < len(sqlText); i++ {
				if sqlText[i] == quote {
					if i+1 < len(sqlText) && sqlText[i+1] == quote {
						i++
						continue
					}
					break
				}
			}
			b.WriteByte(' ')
			continue
		}

		if c == '-' && i+1 < len(sqlText) && sqlText[i+1] == '-' {
			b.WriteByte(' ')
			for i < len(sqlText) && sqlText[i] != '\n' {
				i++
			}
			b.WriteByte('\n')
			continue
		}

		if c == '/' && i+1 < len(sqlText) && sqlText[i+1] == '*' {
			b.WriteByte(' ')
			i += 2
			for i+1 < len(sqlText) && !(sqlText[i] == '*' && sqlText[i+1] == '/') {
				i++
			}
			if i+1 < len(sqlText) {
				i++
			}
			b.WriteByte(' ')
			continue
		}

		b.WriteByte(c)
	}
	return b.String()
}
