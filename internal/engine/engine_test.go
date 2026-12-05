package engine

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/go-tab/lqs/internal/config"
)

func TestQuerySelect(t *testing.T) {
	duck := New(config.Config{
		MaxConcurrent: 1,
		MaxQueue:      1,
		QueryTimeout:  10 * time.Second,
		MaxRows:       10,
		MemoryLimit:   "512MB",
		Threads:       1,
	})

	result, err := duck.Query(context.Background(), QueryRequest{SQL: "SELECT 42 AS answer, 'ok' AS status"})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(result.Rows) != 1 || fmt.Sprint(result.Rows[0]["answer"]) != "42" || result.Rows[0]["status"] != "ok" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestQueryRejectsUnsafeSQL(t *testing.T) {
	duck := New(config.Config{
		MaxConcurrent: 1,
		MaxQueue:      1,
		QueryTimeout:  10 * time.Second,
		MaxRows:       10,
		MemoryLimit:   "512MB",
		Threads:       1,
	})

	if _, err := duck.Query(context.Background(), QueryRequest{SQL: "DELETE FROM x"}); err != ErrUnsafeSQL {
		t.Fatalf("expected ErrUnsafeSQL, got %v", err)
	}
}

func TestODBCAttachmentStatements(t *testing.T) {
	duck := New(config.Config{AllowWriteSQL: false})

	statements, err := duck.attachmentStatements(Attachment{
		Alias: "dm_erp",
		Type:  "dm",
		DSN:   "DSN=EXAMPLE;UID=demo",
		Query: "SELECT * FROM DEMO.ORDERS",
	})
	if err != nil {
		t.Fatalf("odbc statements: %v", err)
	}
	want := `CREATE VIEW "dm_erp" AS SELECT * FROM odbc_query('DSN=EXAMPLE;UID=demo', 'SELECT * FROM DEMO.ORDERS')`
	if len(statements) != 1 || statements[0] != want {
		t.Fatalf("unexpected odbc statements: %v", statements)
	}
}

func TestODBCAttachmentRejectsWriteQuery(t *testing.T) {
	duck := New(config.Config{AllowWriteSQL: false})

	_, err := duck.attachmentStatements(Attachment{
		Alias: "dm_erp",
		Type:  "dm",
		DSN:   "DSN=EXAMPLE",
		Query: "DELETE FROM DEMO.ORDERS",
	})
	if err == nil {
		t.Fatal("expected write query to be rejected")
	}
}

func TestMSSQLAttachmentStatements(t *testing.T) {
	duck := New(config.Config{})

	statements, err := duck.attachmentStatements(Attachment{
		Alias:    "mssql_erp",
		Type:     "sqlserver",
		DSN:      "DRIVER={ODBC Driver 18 for SQL Server};Server=db.example.invalid,1433;Database=sample;TrustServerCertificate=yes",
		User:     "demo",
		Password: "placeholder",
		Query:    "SELECT * FROM dbo.ORDERS",
	})
	if err != nil {
		t.Fatalf("mssql statements: %v", err)
	}
	want := `CREATE VIEW "mssql_erp" AS SELECT * FROM odbc_query('DRIVER={ODBC Driver 18 for SQL Server};Server=db.example.invalid,1433;Database=sample;TrustServerCertificate=yes;UID=demo;PWD=placeholder', 'SELECT * FROM dbo.ORDERS')`
	if len(statements) != 1 || statements[0] != want {
		t.Fatalf("unexpected mssql statements: %v", statements)
	}
}
