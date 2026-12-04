package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-tab/lqs/internal/config"
)

func TestXLSXAttachmentStatements(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "published.xlsx")
	if err := os.WriteFile(path, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	duck := New(config.Config{AllowedFileRoots: []string{dir}})
	statements, err := duck.attachmentStatements(Attachment{
		Alias: "dataset", Type: "xlsx", Path: path,
		Sheet: "销售明细", Range: "A4:D8", Header: true,
	})
	if err != nil {
		t.Fatalf("XLSX 附件: %v", err)
	}
	want := fmt.Sprintf(`CREATE TABLE "dataset" AS SELECT * FROM read_xlsx('%s', sheet = '销售明细', range = 'A4:D8', header = true, stop_at_empty = false)`, path)
	if len(statements) != 1 || statements[0] != want {
		t.Fatalf("XLSX 附件语句不符：%v，期望 %s", statements, want)
	}
}

func TestXLSXAttachmentWithoutRange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "published.xlsx")
	if err := os.WriteFile(path, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	duck := New(config.Config{AllowedFileRoots: []string{dir}})
	statements, err := duck.attachmentStatements(Attachment{Alias: "dataset", Type: "excel", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`CREATE TABLE "dataset" AS SELECT * FROM read_xlsx('%s', header = false, stop_at_empty = false)`, path)
	if len(statements) != 1 || statements[0] != want {
		t.Fatalf("默认 XLSX 附件语句不符：%v，期望 %s", statements, want)
	}
}

func TestXLSXAttachmentRequiresExcelExtension(t *testing.T) {
	extensions, err := requiredExtensions(QueryRequest{
		SQL:         "SELECT * FROM dataset",
		Attachments: []Attachment{{Alias: "dataset", Type: "xlsx"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(extensions) != 1 || extensions[0] != "excel" {
		t.Fatalf("xlsx 附件应请求 excel 扩展，实际：%v", extensions)
	}
}

func TestXLSXAttachmentRejectsInvalidRange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "published.xlsx")
	if err := os.WriteFile(path, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	duck := New(config.Config{AllowedFileRoots: []string{dir}})
	if _, err := duck.attachmentStatements(Attachment{
		Alias: "dataset", Type: "xlsx", Path: path, Range: "A1'; DROP TABLE x --",
	}); err == nil {
		t.Fatal("非法区域应被拒绝")
	}
}

func TestXLSXAttachmentRejectsMissingFile(t *testing.T) {
	duck := New(config.Config{})
	if _, err := duck.attachmentStatements(Attachment{
		Alias: "dataset", Type: "xlsx", Path: filepath.Join(t.TempDir(), "missing.xlsx"),
	}); err == nil {
		t.Fatal("不存在的 XLSX 文件应被拒绝")
	}
}
