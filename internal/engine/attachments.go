package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	_ "github.com/duckdb/duckdb-go/v2"
)

var sheetRangePattern = regexp.MustCompile(`^[A-Za-z]{1,3}[1-9][0-9]*(:[A-Za-z]{1,3}[1-9][0-9]*)?$`)

func requiredExtensions(req QueryRequest) ([]string, error) {
	set := map[string]struct{}{}
	for _, extension := range req.Extensions {
		extension = strings.TrimSpace(strings.ToLower(extension))
		if extension == "odbc" {
			extension = "odbc_scanner"
		}
		if !extensionPattern.MatchString(extension) {
			return nil, fmt.Errorf("invalid extension name %q", extension)
		}
		set[extension] = struct{}{}
	}
	for _, attachment := range req.Attachments {
		switch strings.ToLower(strings.TrimSpace(attachment.Type)) {
		case "mysql":
			set["mysql"] = struct{}{}
		case "postgres", "postgresql":
			set["postgres_scanner"] = struct{}{}
		case "excel", "xlsx":
			set["excel"] = struct{}{}
		case "mssql", "sqlserver":
			set["mssql"] = struct{}{}
		case "odbc", "dm", "dameng":
			set["odbc_scanner"] = struct{}{}
		}
	}

	result := make([]string, 0, len(set))
	for extension := range set {
		result = append(result, extension)
	}
	return result, nil
}

func (e *Engine) attachmentStatements(attachment Attachment) ([]string, error) {
	if !identifierPattern.MatchString(attachment.Alias) {
		return nil, fmt.Errorf("invalid attachment alias %q", attachment.Alias)
	}

	switch strings.ToLower(strings.TrimSpace(attachment.Type)) {
	case "mysql":
		if strings.TrimSpace(attachment.DSN) == "" {
			return nil, fmt.Errorf("mysql attachment %s requires dsn", attachment.Alias)
		}
		return []string{fmt.Sprintf("ATTACH %s AS %s (TYPE mysql, READ_ONLY)", quoteString(attachment.DSN), quoteIdentifier(attachment.Alias))}, nil
	case "postgres", "postgresql":
		if strings.TrimSpace(attachment.DSN) == "" {
			return nil, fmt.Errorf("postgres attachment %s requires dsn", attachment.Alias)
		}
		return []string{fmt.Sprintf("ATTACH %s AS %s (TYPE postgres, READ_ONLY)", quoteString(attachment.DSN), quoteIdentifier(attachment.Alias))}, nil
	case "mssql", "sqlserver":
		if strings.TrimSpace(attachment.DSN) == "" {
			return nil, fmt.Errorf("mssql attachment %s requires dsn (e.g. Server=host,1433;Database=db;User Id=<user>;Password=<password>)", attachment.Alias)
		}
		return []string{fmt.Sprintf("ATTACH %s AS %s (TYPE mssql)", quoteString(attachment.DSN), quoteIdentifier(attachment.Alias))}, nil
	case "odbc", "dm", "dameng":
		return e.odbcAttachmentStatements(attachment)
	case "duckdb":
		if err := e.validateFilePath(attachment.Path); err != nil {
			return nil, err
		}
		return []string{fmt.Sprintf("ATTACH %s AS %s (READ_ONLY)", quoteString(attachment.Path), quoteIdentifier(attachment.Alias))}, nil
	case "excel", "xlsx":
		if err := e.validateFilePath(attachment.Path); err != nil {
			return nil, err
		}
		if err := validateSheetRange(attachment.Range); err != nil {
			return nil, err
		}
		args := quoteString(attachment.Path)
		if sheet := strings.TrimSpace(attachment.Sheet); sheet != "" {
			args += ", sheet = " + quoteString(sheet)
		}
		if cellRange := strings.TrimSpace(attachment.Range); cellRange != "" {
			args += ", range = " + quoteString(cellRange)
		}
		// 显式给出 header 与 stop_at_empty，避免 DuckDB 用首行宽度猜列数、
		// 或遇到美化表里的空行就提前停止读取。
		args += ", header = " + strconv.FormatBool(attachment.Header)
		args += ", stop_at_empty = false"
		return []string{fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM read_xlsx(%s)", quoteIdentifier(attachment.Alias), args)}, nil
	case "parquet":
		// read_parquet 是 DuckDB 内建能力，无需扩展；用户 SQL 里的 read_parquet
		// 仍被 IsReadOnlySQL 拦截，只有附件能声明路径。
		if err := e.validateFilePath(attachment.Path); err != nil {
			return nil, err
		}
		return []string{fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM read_parquet(%s)", quoteIdentifier(attachment.Alias), quoteString(attachment.Path))}, nil
	default:
		return nil, fmt.Errorf("unsupported attachment type %q", attachment.Type)
	}
}

// odbcAttachmentStatements exposes the source-side query as a view (or a
// materialized table) so the outer SQL can join it like a local table.
// The connection-string overload of odbc_query opens and closes the ODBC
// connection automatically, which avoids leaking connection handles.
func (e *Engine) odbcAttachmentStatements(attachment Attachment) ([]string, error) {
	if strings.TrimSpace(attachment.DSN) == "" {
		return nil, fmt.Errorf("odbc attachment %s requires dsn", attachment.Alias)
	}

	query := strings.TrimSpace(attachment.Query)
	if query == "" {
		return nil, fmt.Errorf("odbc attachment %s requires query", attachment.Alias)
	}
	if !e.cfg.AllowWriteSQL && !IsReadOnlySQL(query) {
		return nil, fmt.Errorf("odbc attachment %s query must be read-only: %w", attachment.Alias, ErrUnsafeSQL)
	}

	connectionString := strings.TrimRight(attachment.DSN, ";")
	if attachment.User != "" {
		connectionString += ";UID=" + attachment.User
	}
	if attachment.Password != "" {
		connectionString += ";PWD=" + attachment.Password
	}

	selectSQL := fmt.Sprintf("SELECT * FROM odbc_query(%s, %s)", quoteString(connectionString), quoteString(query))
	statement := "CREATE VIEW %s AS %s"
	if attachment.Materialize {
		statement = "CREATE TABLE %s AS %s"
	}
	return []string{fmt.Sprintf(statement, quoteIdentifier(attachment.Alias), selectSQL)}, nil
}

// validateSheetRange 只允许 A1、A4:D8 这类 Excel 区域，避免把任意字符串拼进 SQL。
func validateSheetRange(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if !sheetRangePattern.MatchString(value) {
		return fmt.Errorf("invalid sheet range %q", value)
	}
	return nil
}

func (e *Engine) validateFilePath(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("attachment path is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	absolute = filepath.Clean(absolute)
	info, err := os.Stat(absolute)
	if err != nil {
		return fmt.Errorf("attachment file not found: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("attachment path is a directory: %s", absolute)
	}

	if len(e.cfg.AllowedFileRoots) == 0 {
		return nil
	}
	for _, root := range e.cfg.AllowedFileRoots {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rootAbs = filepath.Clean(rootAbs)
		if absolute == rootAbs || strings.HasPrefix(absolute, rootAbs+string(os.PathSeparator)) {
			return nil
		}
	}
	return fmt.Errorf("attachment file is outside DUCKDB_FILE_ROOTS: %s", absolute)
}
