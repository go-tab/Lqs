// Package sqlguard 提供纯 Go 的只读 SQL 守卫，供 CGO worker 与零 CGO 客户端共用。
package sqlguard

import (
	"regexp"
	"strings"
)

var (
	forbiddenSQLWords = regexp.MustCompile(`(?i)\b(ATTACH|DETACH|INSTALL|LOAD|COPY|EXPORT|IMPORT|PRAGMA|CALL|CREATE|DROP|ALTER|INSERT|UPDATE|DELETE|TRUNCATE|SET|RESET|CHECKPOINT|VACUUM|FORCE|EXECUTE)\b`)
	forbiddenSQLFuncs = regexp.MustCompile(`(?i)\b(read_csv|read_csv_auto|read_parquet|parquet_scan|read_json|read_json_auto|json_scan|read_xlsx|read_xls|read_text|read_blob|glob|sqlite_scan|postgres_scan|mysql_scan|httpfs)\b`)
)

// IsReadOnlySQL is a deliberately conservative guard for the POC.
// It strips comments and quoted literals, then allows only one SELECT/WITH statement.
func IsReadOnlySQL(sqlText string) bool {
	clean := stripSQLNoise(sqlText)
	clean = strings.TrimSpace(clean)
	if clean == "" {
		return false
	}

	// Allow one optional trailing semicolon, but reject stacked statements.
	body := strings.TrimSpace(strings.TrimSuffix(clean, ";"))
	if strings.Contains(body, ";") {
		return false
	}

	words := strings.Fields(body)
	if len(words) == 0 {
		return false
	}
	first := strings.ToUpper(words[0])
	if first != "SELECT" && first != "WITH" {
		return false
	}
	if forbiddenSQLWords.MatchString(body) {
		return false
	}
	if forbiddenSQLFuncs.MatchString(body) {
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
