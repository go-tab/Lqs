// Package sqlguard 提供纯 Go 的只读 SQL 守卫，供 CGO worker 与零 CGO 客户端共用。
package sqlguard

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// GuardEnv 控制 SQL 守卫；默认关闭，显式设为真值时才启用只读策略。
const GuardEnv = "LQS_SQL_GUARD"

var (
	forbiddenSQLWords = regexp.MustCompile(`(?i)\b(COPY|EXPORT|IMPORT|PRAGMA|CALL|CREATE|DROP|ALTER|INSERT|UPDATE|DELETE|TRUNCATE|SET|RESET|CHECKPOINT|VACUUM|FORCE|EXECUTE|INSTALL)\b`)
	// 变量控制语句只放行 SET/RESET VARIABLE；引擎参数类 SET 仍由 forbiddenSQLWords 拒绝。
	forbiddenSQLWordsNoSetReset = regexp.MustCompile(`(?i)\b(COPY|EXPORT|IMPORT|PRAGMA|CALL|CREATE|DROP|ALTER|INSERT|UPDATE|DELETE|TRUNCATE|CHECKPOINT|VACUUM|FORCE|EXECUTE|INSTALL)\b`)
	forbiddenSQLFuncs           = regexp.MustCompile(`(?i)\b(read_csv|read_csv_auto|read_parquet|parquet_scan|read_json|read_json_auto|json_scan|read_xlsx|read_xls|read_text|read_blob|glob|sqlite_scan|postgres_scan|mysql_scan|httpfs)\b`)
	setVariablePattern          = regexp.MustCompile(`(?i)^SET\s+VARIABLE\s+[A-Za-z_][A-Za-z0-9_]*\s*=`)
	resetVariablePattern        = regexp.MustCompile(`(?i)^RESET\s+VARIABLE\s+[A-Za-z_][A-Za-z0-9_]*\s*$`)
)

// GuardEnabled 返回是否启用 SQL 守卫。
// 未设置或为 0/false/off/no 时关闭；其他非空值（含无法识别的值）一律按开启处理，
// 避免拼写错误意外关闭守卫。
func GuardEnabled() bool {
	raw, ok := os.LookupEnv(GuardEnv)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// IsReadOnlySQL 校验 SQL 不含写操作与直接文件读取。
// 调用方是可信的数据开发，允许 LOAD / ATTACH / DETACH 与 SELECT 组成多语句，
// 以便直接使用数据库扩展接入数据源。
func IsReadOnlySQL(sqlText string) bool {
	return IsReadOnlySQLWithRoots(sqlText, nil)
}

// IsReadOnlySQLWithRoots 校验只读 SQL：写操作一律禁止；文件读取函数仅当
// 其字面量路径（调用内第一个字符串实参）落在允许根目录内时放行。
// roots 为空时文件读取函数一律拒绝（fail-closed），与旧版 IsReadOnlySQL 同语义。
// 路径先 Clean 再比前缀，.. 穿越与相对路径一律拒绝。
func IsReadOnlySQLWithRoots(sqlText string, roots []string) bool {
	clean := strings.TrimSpace(stripSQLComments(sqlText))
	if clean == "" {
		return false
	}

	words := strings.Fields(clean)
	if len(words) == 0 {
		return false
	}
	first := strings.ToUpper(words[0])
	variableStatement := false
	switch first {
	case "SELECT", "WITH", "LOAD", "ATTACH", "DETACH":
	case "SET":
		if !setVariablePattern.MatchString(clean) {
			return false
		}
		variableStatement = true
	case "RESET":
		if !resetVariablePattern.MatchString(clean) {
			return false
		}
		variableStatement = true
	default:
		return false
	}
	// 关键词检查在剥掉字符串内容的版本上做，避免误伤用户数据
	stripped := stripSQLNoise(sqlText)
	forbidden := forbiddenSQLWords
	if variableStatement {
		forbidden = forbiddenSQLWordsNoSetReset
	}
	if forbidden.MatchString(stripped) {
		return false
	}
	if !forbiddenSQLFuncs.MatchString(stripped) {
		return true
	}
	if len(roots) == 0 {
		return false
	}
	// 逐个文件读取调用校验字面量路径；任一调用不合规即整体拒绝
	for _, call := range findFileFuncCalls(clean) {
		if !pathUnderRoots(call, roots) {
			return false
		}
	}
	return true
}

// fileFuncCall 一次文件读取调用的顶层字符串实参（按出现顺序）。
type fileFuncCall []string

// findFileFuncCalls 扫描 SQL（保留字符串内容），定位引号外的文件读取函数名，
// 取其括号内顶层单引号字符串实参。嵌套括号内的字符串不计入顶层。
func findFileFuncCalls(sql string) []fileFuncCall {
	var calls []fileFuncCall
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if c == '\'' || c == '"' || c == '`' {
			i = skipQuoted(sql, i)
			continue
		}
		if !isIdentStart(c) {
			continue
		}
		j := i
		for j < len(sql) && isIdentPart(sql[j]) {
			j++
		}
		word := sql[i:j]
		if !forbiddenSQLFuncs.MatchString(word) || !isWordBoundary(sql, i, j) {
			i = j - 1
			continue
		}
		// 函数名后跳过空白找左括号；不是调用形态（如列名同名）则跳过
		k := j
		for k < len(sql) && (sql[k] == ' ' || sql[k] == '\t' || sql[k] == '\n' || sql[k] == '\r') {
			k++
		}
		if k >= len(sql) || sql[k] != '(' {
			i = j - 1
			continue
		}
		var literals []string
		depth := 0
		for p := k; p < len(sql); p++ {
			ch := sql[p]
			if ch == '\'' {
				end := skipQuoted(sql, p)
				if depth == 1 {
					literals = append(literals, unquoteSQL(sql[p:end+1]))
				}
				p = end
				continue
			}
			if ch == '"' || ch == '`' {
				p = skipQuoted(sql, p)
				continue
			}
			if ch == '(' {
				depth++
				continue
			}
			if ch == ')' {
				depth--
				if depth == 0 {
					i = p
					break
				}
			}
		}
		calls = append(calls, literals)
	}
	return calls
}

// pathUnderRoots 调用的第一个字符串实参视为路径，须为绝对路径且落在某个允许根内。
func pathUnderRoots(call fileFuncCall, roots []string) bool {
	if len(call) == 0 {
		return false
	}
	path := filepath.Clean(call[0])
	if !filepath.IsAbs(path) {
		return false
	}
	for _, root := range roots {
		cleanRoot := filepath.Clean(strings.TrimSpace(root))
		if cleanRoot == "." || cleanRoot == "" {
			continue
		}
		if path == cleanRoot || strings.HasPrefix(path, cleanRoot+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func isWordBoundary(sql string, start, end int) bool {
	if start > 0 && isIdentPart(sql[start-1]) {
		return false
	}
	if end < len(sql) && isIdentPart(sql[end]) {
		return false
	}
	return true
}

// skipQuoted 返回闭合引号的下标（sql[start] 为引号）；未闭合时返回末尾。
func skipQuoted(sql string, start int) int {
	quote := sql[start]
	for i := start + 1; i < len(sql); i++ {
		if sql[i] == quote {
			if i+1 < len(sql) && sql[i+1] == quote {
				i++
				continue
			}
			return i
		}
	}
	return len(sql) - 1
}

// unquoteSQL 去掉首尾引号并还原 doubled 引号转义。
func unquoteSQL(literal string) string {
	if len(literal) < 2 {
		return literal
	}
	inner := literal[1 : len(literal)-1]
	return strings.ReplaceAll(inner, "''", "'")
}

// stripSQLComments 只剥注释、保留字符串内容，供路径实参提取使用。
func stripSQLComments(sqlText string) string {
	var b strings.Builder
	b.Grow(len(sqlText))
	for i := 0; i < len(sqlText); i++ {
		c := sqlText[i]
		if c == '\'' || c == '"' || c == '`' {
			end := skipQuoted(sqlText, i)
			b.WriteString(sqlText[i : end+1])
			i = end
			continue
		}
		if c == '-' && i+1 < len(sqlText) && sqlText[i+1] == '-' {
			for i < len(sqlText) && sqlText[i] != '\n' {
				i++
			}
			b.WriteByte('\n')
			continue
		}
		if c == '/' && i+1 < len(sqlText) && sqlText[i+1] == '*' {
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
