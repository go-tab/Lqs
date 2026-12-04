package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-tab/lqs/internal/config"
)

func TestParquetAttachmentStatements(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dataset.parquet")
	if err := os.WriteFile(path, []byte("placeholder"), 0o644); err != nil {
		t.Fatalf("准备 Parquet 文件: %v", err)
	}

	duck := New(config.Config{AllowedFileRoots: []string{dir}})
	statements, err := duck.attachmentStatements(Attachment{
		Alias: "dataset",
		Type:  "parquet",
		Path:  path,
	})
	if err != nil {
		t.Fatalf("parquet 附件: %v", err)
	}
	want := fmt.Sprintf(`CREATE TABLE "dataset" AS SELECT * FROM read_parquet('%s')`, path)
	if len(statements) != 1 || statements[0] != want {
		t.Fatalf("parquet 附件语句不符：%v，期望 %s", statements, want)
	}
}

func TestParquetAttachmentRejectsMissingFile(t *testing.T) {
	duck := New(config.Config{})
	_, err := duck.attachmentStatements(Attachment{
		Alias: "dataset",
		Type:  "parquet",
		Path:  filepath.Join(t.TempDir(), "missing.parquet"),
	})
	if err == nil {
		t.Fatal("期望不存在的 Parquet 文件被拒绝")
	}
}

func TestParquetAttachmentNeedsNoExtension(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dataset.parquet")
	if err := os.WriteFile(path, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	extensions, err := requiredExtensions(QueryRequest{
		SQL:         "SELECT * FROM dataset",
		Attachments: []Attachment{{Alias: "dataset", Type: "parquet", Path: path}},
	})
	if err != nil {
		t.Fatalf("扩展名解析: %v", err)
	}
	if len(extensions) != 0 {
		t.Fatalf("read_parquet 是内建能力，不应请求扩展，实际：%v", extensions)
	}
}
