package client

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateQuackURI(t *testing.T) {
	valid := []string{"quack://localhost:9494", "quack://127.0.0.1", "quack://localhost"}
	for _, uri := range valid {
		if _, err := validateQuackURI(uri); err != nil {
			t.Fatalf("validateQuackURI(%q) 意外失败: %v", uri, err)
		}
	}
	invalid := []string{
		"",
		"http://localhost:9494",
		"quack://example.com:9494",
		"quack://demo:placeholder@localhost:9494",
		"quack://localhost:9494?token=placeholder",
	}
	for _, uri := range invalid {
		if _, err := validateQuackURI(uri); err == nil {
			t.Fatalf("validateQuackURI(%q) 应拒绝", uri)
		}
	}
}

func TestQuackClientRejectsDangerousSQLBeforeDial(t *testing.T) {
	t.Setenv("LQS_SQL_GUARD", "1")
	client := &QuackClient{URI: "quack://localhost:9494"}
	for _, sql := range []string{
		"DELETE FROM dataset",
		"SELECT * FROM read_parquet('/etc/passwd')",
		"SELECT * FROM read_xlsx('/etc/passwd')",
		"SELECT 1; DELETE FROM dataset",
		"SET memory_limit = '2GB'",
	} {
		_, err := client.Query(context.Background(), WorkerQueryRequest{SQL: sql})
		var workerErr *WorkerError
		if !errors.As(err, &workerErr) {
			t.Fatalf("%q 应返回 WorkerError，实际 %v", sql, err)
		}
		if workerErr.Status != 400 {
			t.Fatalf("%q 期望 HTTP 400，实际 %d", sql, workerErr.Status)
		}
	}
}

func TestQuackClientSQLGuardEnvSwitch(t *testing.T) {
	client := &QuackClient{AllowedFileRoots: []string{"/data"}}
	statements := splitSQLStatements("CREATE TEMP TABLE t AS SELECT 1; SELECT * FROM t")

	t.Run("默认关闭放行任意 SQL", func(t *testing.T) {
		t.Setenv("LQS_SQL_GUARD", "")
		if err := client.enforceSQLGuard(statements); err != nil {
			t.Fatalf("守卫关闭时应放行任意 SQL: %v", err)
		}
	})

	t.Run("显式开启恢复只读", func(t *testing.T) {
		t.Setenv("LQS_SQL_GUARD", "1")
		if err := client.enforceSQLGuard(statements); err == nil {
			t.Fatal("守卫开启时应拒绝 CREATE")
		}
	})

	t.Run("无法识别的值按开启", func(t *testing.T) {
		t.Setenv("LQS_SQL_GUARD", "typo")
		if err := client.enforceSQLGuard(statements); err == nil {
			t.Fatal("无法识别的开关值应按开启处理")
		}
	})

	t.Run("开启时仍放行会话变量", func(t *testing.T) {
		t.Setenv("LQS_SQL_GUARD", "1")
		variableStatements := splitSQLStatements("SET VARIABLE probe = 42; SELECT getvariable('probe') AS answer")
		if err := client.enforceSQLGuard(variableStatements); err != nil {
			t.Fatalf("会话变量语句应继续放行: %v", err)
		}
	})
}

func TestQuackClientAttachmentSQL(t *testing.T) {
	dir := t.TempDir()
	client := &QuackClient{AllowedFileRoots: []string{dir}}

	xlsxPath := filepath.Join(dir, "dataset'o.xlsx")
	if err := os.WriteFile(xlsxPath, []byte("xlsx"), 0o644); err != nil {
		t.Fatal(err)
	}
	sql, err := client.attachmentSQL(WorkerAttachment{
		Alias: "dataset", Type: "xlsx", Path: xlsxPath,
		Sheet: "销售明细", Range: "A4:D8", Header: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		`CREATE OR REPLACE TEMP TABLE "dataset"`,
		"read_xlsx(",
		"sheet = '销售明细'",
		"range = 'A4:D8'",
		"header = true",
		"stop_at_empty = false",
	} {
		if !strings.Contains(sql, fragment) {
			t.Errorf("XLSX 附件 SQL 缺少 %q: %s", fragment, sql)
		}
	}
	if !strings.Contains(sql, "dataset''o.xlsx") {
		t.Errorf("附件路径没有正确转义单引号: %s", sql)
	}

	parquetPath := filepath.Join(dir, "dataset'o.parquet")
	if err := os.WriteFile(parquetPath, []byte("parquet"), 0o644); err != nil {
		t.Fatal(err)
	}
	parquetSQL, err := client.attachmentSQL(WorkerAttachment{Alias: "dataset", Type: "parquet", Path: parquetPath})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(parquetSQL, "read_parquet(") || strings.Contains(parquetSQL, "header =") {
		t.Fatalf("Parquet 附件 SQL 不符: %s", parquetSQL)
	}
	if !strings.Contains(parquetSQL, "dataset''o.parquet") {
		t.Fatalf("Parquet 附件路径没有正确转义单引号: %s", parquetSQL)
	}

	for name, attachment := range map[string]WorkerAttachment{
		"不支持的类型": {Alias: "dataset", Type: "mysql", Path: xlsxPath},
		"非法别名":   {Alias: "bad alias", Type: "xlsx", Path: xlsxPath},
		"非法区域":   {Alias: "dataset", Type: "xlsx", Path: xlsxPath, Range: "A1;DROP"},
	} {
		if _, err := client.attachmentSQL(attachment); err == nil {
			t.Errorf("%s 应被拒绝", name)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.xlsx")
	if err := os.WriteFile(outside, []byte("xlsx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := client.attachmentSQL(WorkerAttachment{Alias: "dataset", Type: "xlsx", Path: outside}); err == nil {
		t.Fatal("允许目录外的附件应被拒绝")
	}
}

func TestSplitSQLStatementsRespectsQuotesAndComments(t *testing.T) {
	stmts := splitSQLStatements("-- header; comment\nSELECT 'a;b' AS s; /* block; comment */ SELECT 42 AS answer; -- tail")
	if len(stmts) != 2 {
		t.Fatalf("期望 2 条语句，实际 %d: %+v", len(stmts), stmts)
	}
	if !strings.Contains(stmts[0].clean, "'a;b'") {
		t.Fatalf("字符串里的分号被错误拆分: %+v", stmts[0])
	}
	if !strings.Contains(stmts[1].clean, "SELECT 42 AS answer") {
		t.Fatalf("块注释后的语句解析错误: %+v", stmts[1])
	}
	if !isResultStatement(stmts[0].clean) || !isResultStatement(stmts[1].clean) {
		t.Fatalf("结果语句识别错误: %+v", stmts)
	}
}

func TestSplitSQLStatementsIdentifiesSetupStatements(t *testing.T) {
	stmts := splitSQLStatements("LOAD quack; ATTACH '' AS probe (TYPE SQLITE); SELECT 7 AS answer;")
	if len(stmts) != 3 {
		t.Fatalf("期望 3 条语句，实际 %d: %+v", len(stmts), stmts)
	}
	if isResultStatement(stmts[0].clean) || isResultStatement(stmts[1].clean) {
		t.Fatalf("LOAD/ATTACH 不应被识别为结果语句: %+v", stmts)
	}
	if !isResultStatement(stmts[2].clean) {
		t.Fatalf("SELECT 应被识别为结果语句: %+v", stmts[2])
	}
}

// TestQuackClientLive 用真实 DuckDB CLI Quack 服务做可选回归；默认跳过。
func TestQuackClientLive(t *testing.T) {
	uri := os.Getenv("DUCKDB_QUACK_URI")
	if strings.TrimSpace(uri) == "" {
		t.Skip("未设置 DUCKDB_QUACK_URI")
	}
	client := &QuackClient{URI: uri, Token: os.Getenv("DUCKDB_QUACK_TOKEN")}
	result, err := client.Query(context.Background(), WorkerQueryRequest{SQL: "SELECT 42 AS answer"})
	if err != nil {
		t.Fatalf("Quack 查询失败: %v", err)
	}
	if len(result.Columns) != 1 || result.Columns[0] != "answer" || len(result.Rows) != 1 || result.Rows[0]["answer"] != float64(42) {
		t.Fatalf("SELECT 42 结果不符: %+v", result)
	}

	result, err = client.Query(context.Background(), WorkerQueryRequest{SQL: "SELECT 1 AS first_value; SELECT 42 AS answer"})
	if err != nil {
		t.Fatalf("多语句 Quack 查询失败: %v", err)
	}
	if len(result.Columns) != 1 || result.Columns[0] != "answer" || len(result.Rows) != 1 || result.Rows[0]["answer"] != float64(42) {
		t.Fatalf("多语句应返回最后 SELECT 结果，实际: %+v", result)
	}

	result, err = client.Query(context.Background(), WorkerQueryRequest{SQL: "SET VARIABLE probe = 42; SELECT getvariable('probe') AS answer"})
	if err != nil {
		t.Fatalf("会话变量多语句查询失败: %v", err)
	}
	if len(result.Columns) != 1 || result.Columns[0] != "answer" || len(result.Rows) != 1 || result.Rows[0]["answer"] != float64(42) {
		t.Fatalf("会话变量应传递给后续语句，实际: %+v", result)
	}
}
