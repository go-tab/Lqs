package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/gizmodata/adbc-driver-quack/driver/quack"
	"github.com/go-tab/lqs/internal/sqlguard"
)

const defaultQuackTimeout = 30 * time.Second

// QuackClient 通过独立 DuckDB CLI 的 Quack 服务执行只读查询。
// 它只依赖纯 Go 的 ADBC 驱动，不需要本地 libduckdb，也不使用 CGO。
type QuackClient struct {
	URI              string
	Token            string
	AllowedFileRoots []string
	Timeout          time.Duration
}

var _ Worker = (*QuackClient)(nil)

// Query 把 XLSX / Parquet 附件声明成临时表，再执行 SQL。
// SQL 守卫默认关闭，由 LQS_SQL_GUARD=1 显式启用；多语句按分号拆开后逐条执行，
// 最后一条 SELECT/WITH 的结果作为查询返回。
func (c *QuackClient) Query(ctx context.Context, req WorkerQueryRequest) (*WorkerQueryResult, error) {
	uri, err := validateQuackURI(c.URI)
	if err != nil {
		return nil, &WorkerError{Status: 400, Code: 1, Message: err.Error()}
	}
	statements := splitSQLStatements(req.SQL)
	if len(statements) == 0 {
		return nil, &WorkerError{Status: 400, Code: 1, Message: "SQL 不能为空"}
	}
	if err := c.enforceSQLGuard(statements); err != nil {
		return nil, err
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = defaultQuackTimeout
	}
	if req.TimeoutMS > 0 {
		timeout = time.Duration(req.TimeoutMS) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	options := map[string]string{
		quack.OptionURI:            uri,
		quack.OptionConnectTimeout: timeout.String(),
		quack.OptionRequestTimeout: timeout.String(),
	}
	if token := strings.TrimSpace(c.Token); token != "" {
		options[quack.OptionToken] = token
	}

	database, err := quack.NewDriver(memory.DefaultAllocator).NewDatabase(options)
	if err != nil {
		return nil, quackError("创建 Quack database", err)
	}
	defer database.Close()

	connection, err := database.Open(ctx)
	if err != nil {
		return nil, quackError("连接 Quack 服务", err)
	}
	defer connection.Close()

	startedAt := time.Now()
	for _, attachment := range req.Attachments {
		setupSQL, err := c.attachmentSQL(attachment)
		if err != nil {
			return nil, err
		}
		if err := execQuack(ctx, connection, setupSQL); err != nil {
			return nil, quackError("声明文件附件", err)
		}
	}

	lastResult := -1
	for i, stmt := range statements {
		if isResultStatement(stmt.clean) {
			lastResult = i
		}
	}
	if lastResult < 0 {
		for _, stmt := range statements {
			if err := execQuack(ctx, connection, stmt.text); err != nil {
				return nil, quackError("执行只读语句", err)
			}
		}
		return &WorkerQueryResult{
			Columns:    []string{},
			Rows:       []map[string]any{},
			DurationMS: time.Since(startedAt).Milliseconds(),
		}, nil
	}

	columns := []string{}
	rows := make([]map[string]any, 0)
	truncated := false
	for i, stmt := range statements {
		if i != lastResult {
			if err := execQuack(ctx, connection, stmt.text); err != nil {
				return nil, quackError("执行前置语句", err)
			}
			continue
		}

		statement, err := connection.NewStatement()
		if err != nil {
			return nil, quackError("创建 Quack statement", err)
		}
		if err := statement.SetSqlQuery(strings.TrimSpace(stmt.text)); err != nil {
			statement.Close()
			return nil, quackError("设置 Quack SQL", err)
		}
		reader, _, err := statement.ExecuteQuery(ctx)
		if err != nil {
			statement.Close()
			return nil, quackError("执行 Quack 查询", err)
		}

		fields := reader.Schema().Fields()
		columns = make([]string, len(fields))
		for j, field := range fields {
			columns[j] = field.Name
		}
		for reader.Next() {
			record := reader.RecordBatch()
			if record == nil {
				continue
			}
			for row := 0; row < int(record.NumRows()); row++ {
				if req.MaxRows > 0 && len(rows) >= req.MaxRows {
					truncated = true
					break
				}
				values := make(map[string]any, len(columns))
				for column, name := range columns {
					values[name] = arrowValue(record.Column(column).GetOneForMarshal(row))
				}
				rows = append(rows, values)
			}
			if truncated {
				break
			}
		}
		readErr := reader.Err()
		reader.Release()
		statement.Close()
		if readErr != nil {
			return nil, quackError("读取 Quack 结果", readErr)
		}
	}

	return &WorkerQueryResult{
		Columns:    columns,
		Rows:       rows,
		RowCount:   len(rows),
		Truncated:  truncated,
		DurationMS: time.Since(startedAt).Milliseconds(),
	}, nil
}

// enforceSQLGuard 在守卫开启时逐条校验 SQL；默认关闭时直接放行，由管理员自担风险。
func (c *QuackClient) enforceSQLGuard(statements []sqlStatement) error {
	if !sqlguard.GuardEnabled() {
		return nil
	}
	for _, stmt := range statements {
		if !sqlguard.IsReadOnlySQLWithRoots(stmt.text, c.AllowedFileRoots) {
			return &WorkerError{Status: 400, Code: 1, Message: "SQL 含被禁止的写操作或越出允许根目录的文件读取"}
		}
	}
	return nil
}

// attachmentSQL 只接受 XLSX 与 Parquet 附件；路径、别名与区域都先校验再拼进 SQL。
func (c *QuackClient) attachmentSQL(attachment WorkerAttachment) (string, error) {
	if !fieldPattern.MatchString(attachment.Alias) {
		return "", &WorkerError{Status: 400, Code: 1, Message: fmt.Sprintf("附件别名 %q 不合法", attachment.Alias)}
	}
	if err := validateSheetRange(attachment.Range); err != nil {
		return "", &WorkerError{Status: 400, Code: 1, Message: err.Error()}
	}
	path, err := c.validateFilePath(attachment.Path)
	if err != nil {
		return "", &WorkerError{Status: 400, Code: 1, Message: err.Error()}
	}
	table := "CREATE OR REPLACE TEMP TABLE " + quoteIdentifier(attachment.Alias) + " AS SELECT * FROM "
	switch strings.ToLower(strings.TrimSpace(attachment.Type)) {
	case "excel", "xlsx":
		args := quoteString(path)
		if sheet := strings.TrimSpace(attachment.Sheet); sheet != "" {
			args += ", sheet = " + quoteString(sheet)
		}
		if cellRange := strings.TrimSpace(attachment.Range); cellRange != "" {
			args += ", range = " + quoteString(cellRange)
		}
		args += ", header = " + strconv.FormatBool(attachment.Header)
		args += ", stop_at_empty = false"
		return table + "read_xlsx(" + args + ")", nil
	case "parquet":
		return table + "read_parquet(" + quoteString(path) + ")", nil
	default:
		return "", &WorkerError{Status: 400, Code: 1, Message: fmt.Sprintf("Quack 客户端只支持 xlsx / parquet 附件，收到 %q", attachment.Type)}
	}
}

func (c *QuackClient) validateFilePath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("附件路径不能为空")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	absolute = filepath.Clean(absolute)
	info, err := os.Stat(absolute)
	if err != nil {
		return "", fmt.Errorf("附件文件不存在: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("附件路径是目录: %s", absolute)
	}
	for _, root := range c.AllowedFileRoots {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rootAbs = filepath.Clean(rootAbs)
		if absolute == rootAbs || strings.HasPrefix(absolute, rootAbs+string(os.PathSeparator)) {
			return absolute, nil
		}
	}
	if len(c.AllowedFileRoots) > 0 {
		return "", fmt.Errorf("附件文件不在允许目录内: %s", absolute)
	}
	return absolute, nil
}

type sqlStatement struct {
	text  string
	clean string
}

// splitSQLStatements 按顶层分号拆分用户 SQL；字符串、标识符引号与注释内的分号不拆分。
// clean 是不含注释的版本，只用于识别首关键字和过滤纯注释语句。
func splitSQLStatements(sql string) []sqlStatement {
	var stmts []sqlStatement
	var text, clean strings.Builder
	var quote byte
	lineComment := false
	blockDepth := 0

	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if lineComment {
			text.WriteByte(c)
			if c == '\n' {
				lineComment = false
				clean.WriteByte('\n')
			}
			continue
		}
		if blockDepth > 0 {
			text.WriteByte(c)
			if c == '/' && i+1 < len(sql) && sql[i+1] == '*' {
				blockDepth++
				text.WriteByte('*')
				i++
				continue
			}
			if c == '*' && i+1 < len(sql) && sql[i+1] == '/' {
				text.WriteByte('/')
				i++
				blockDepth--
				if blockDepth == 0 {
					clean.WriteByte(' ')
				}
			}
			continue
		}
		if quote != 0 {
			text.WriteByte(c)
			clean.WriteByte(c)
			if c == quote {
				if i+1 < len(sql) && sql[i+1] == quote {
					text.WriteByte(quote)
					clean.WriteByte(quote)
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"' || c == '`':
			quote = c
			text.WriteByte(c)
			clean.WriteByte(c)
		case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
			lineComment = true
			text.WriteByte(c)
			text.WriteByte('-')
			i++
		case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
			blockDepth = 1
			text.WriteByte(c)
			text.WriteByte('*')
			i++
		case c == ';':
			appendSQLStatement(&stmts, text, clean)
			text.Reset()
			clean.Reset()
		default:
			text.WriteByte(c)
			clean.WriteByte(c)
		}
	}
	appendSQLStatement(&stmts, text, clean)
	return stmts
}

func appendSQLStatement(stmts *[]sqlStatement, text, clean strings.Builder) {
	if strings.TrimSpace(clean.String()) == "" {
		return
	}
	*stmts = append(*stmts, sqlStatement{
		text:  strings.TrimSpace(text.String()),
		clean: strings.TrimSpace(clean.String()),
	})
}

func isResultStatement(clean string) bool {
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return false
	}
	switch strings.ToUpper(fields[0]) {
	case "SELECT", "WITH":
		return true
	default:
		return false
	}
}

func execQuack(ctx context.Context, connection adbc.Connection, sql string) error {
	statement, err := connection.NewStatement()
	if err != nil {
		return err
	}
	defer statement.Close()
	if err := statement.SetSqlQuery(sql); err != nil {
		return err
	}
	reader, _, err := statement.ExecuteQuery(ctx)
	if err != nil {
		return err
	}
	defer reader.Release()
	for reader.Next() {
	}
	return reader.Err()
}

// validateQuackURI 只放行本机 Quack 服务：它是内部分析进程，token 不应发给任意主机。
func validateQuackURI(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("Quack 地址不能为空")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "quack" || parsed.Host == "" {
		return "", fmt.Errorf("Quack 地址不合法：%q", raw)
	}
	host := parsed.Hostname()
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return "", fmt.Errorf("Quack 只允许本机地址，收到 %q", host)
	}
	if parsed.User != nil || parsed.RawQuery != "" {
		return "", errors.New("Quack 地址不得携带用户名、密码或查询参数；token 请单独传入")
	}
	return parsed.String(), nil
}

func quackError(action string, err error) error {
	return &WorkerError{Status: 502, Code: 2, Message: fmt.Sprintf("%s: %v", action, err)}
}

func arrowValue(value any) any {
	switch typed := value.(type) {
	case nil:
		return nil
	case string, bool, float64, time.Time:
		return typed
	case int:
		return float64(typed)
	case int8:
		return float64(typed)
	case int16:
		return float64(typed)
	case int32:
		return float64(typed)
	case int64:
		return float64(typed)
	case uint:
		return float64(typed)
	case uint8:
		return float64(typed)
	case uint16:
		return float64(typed)
	case uint32:
		return float64(typed)
	case uint64:
		return float64(typed)
	case float32:
		return float64(typed)
	case []byte:
		return string(typed)
	default:
		return fmt.Sprint(typed)
	}
}
