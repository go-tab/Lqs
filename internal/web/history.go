package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-tab/lqs/client"
	_ "modernc.org/sqlite" // 纯 Go 驱动，零 CGO；不引入 mattn/go-sqlite3。
)

// HistoryRecord 是一次查询的历史摘要。刻意不保存 token、附件路径、数据源凭据，
// 只留调试需要的 SQL、执行结果与附件类型摘要（alias/type）。
type HistoryRecord struct {
	ID          int64           `json:"id"`
	CreatedAt   string          `json:"created_at"`
	SQL         string          `json:"sql"`
	OK          bool            `json:"ok"`
	RowCount    int             `json:"row_count"`
	Truncated   bool            `json:"truncated"`
	DurationMS  int64           `json:"duration_ms"`
	Error       string          `json:"error,omitempty"`
	Attachments json.RawMessage `json:"attachments,omitempty"`
}

type attachmentSummary struct {
	Alias string `json:"alias"`
	Type  string `json:"type"`
}

// HistoryStore 用 SQLite 持久化查询历史，Web 启动时自动建库建表。
type HistoryStore struct {
	db *sql.DB
}

// historyPath 返回历史库路径：默认与配置同目录，可用 LQS_HISTORY_DB 覆盖。
func historyPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv("LQS_HISTORY_DB")); override != "" {
		return override, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("定位用户配置目录失败: %w", err)
	}
	return filepath.Join(base, "lqs", "history.sqlite3"), nil
}

// NewHistoryStore 打开（或创建）历史库并建表。Web 启动时自动调用；目录 0700、文件 0600。
func NewHistoryStore() (*HistoryStore, error) {
	path, err := historyPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("创建历史目录失败: %w", err)
	}
	// SQLite 新建文件默认跟随 umask；先以 0600 创建，避免 SQL 被同机其他用户读取。
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("创建历史库失败: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("关闭历史库初始化文件失败: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("打开历史库失败: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite 单写者，串行化避免锁竞争
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接历史库失败: %w", err)
	}
	store := &HistoryStore{db: db}
	if err := store.init(); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

func (s *HistoryStore) init() error {
	const schema = `
CREATE TABLE IF NOT EXISTS query_history (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  created_at   TEXT    NOT NULL,
  sql_text     TEXT    NOT NULL,
  ok           INTEGER NOT NULL,
  row_count    INTEGER NOT NULL DEFAULT 0,
  truncated    INTEGER NOT NULL DEFAULT 0,
  duration_ms  INTEGER NOT NULL DEFAULT 0,
  error        TEXT    NOT NULL DEFAULT '',
  attachments  TEXT    NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS idx_query_history_created ON query_history(created_at DESC);
`
	_, err := s.db.Exec(schema)
	return err
}

// Add 记录一次查询。token 与附件路径不会进入本表。
func (s *HistoryStore) Add(ctx context.Context, sqlText string, attachments []attachmentSummary, ok bool, rowCount int, truncated bool, durationMS int64, errText string) error {
	summary, err := json.Marshal(attachments)
	if err != nil {
		summary = []byte("[]")
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO query_history(created_at, sql_text, ok, row_count, truncated, duration_ms, error, attachments)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		time.Now().Format(time.RFC3339Nano),
		sqlText,
		boolToInt(ok),
		rowCount,
		boolToInt(truncated),
		durationMS,
		errText,
		string(summary),
	)
	if err != nil {
		return err
	}
	// 只保留最近 500 条，避免本地库无限增长。
	_, err = s.db.ExecContext(ctx, `
DELETE FROM query_history WHERE id NOT IN (
  SELECT id FROM query_history ORDER BY id DESC LIMIT 500
)`)
	return err
}

// List 返回最近 limit 条历史（limit<=0 时用 50）。
func (s *HistoryStore) List(ctx context.Context, limit int) ([]HistoryRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, created_at, sql_text, ok, row_count, truncated, duration_ms, error, attachments
FROM query_history ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	records := make([]HistoryRecord, 0)
	for rows.Next() {
		var rec HistoryRecord
		var okInt, truncInt int
		var attachments string
		if err := rows.Scan(&rec.ID, &rec.CreatedAt, &rec.SQL, &okInt, &rec.RowCount, &truncInt, &rec.DurationMS, &rec.Error, &attachments); err != nil {
			return nil, err
		}
		rec.OK = okInt != 0
		rec.Truncated = truncInt != 0
		rec.Attachments = json.RawMessage(attachments)
		records = append(records, rec)
	}
	return records, rows.Err()
}

// Delete 删除单条历史。
func (s *HistoryStore) Delete(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM query_history WHERE id = ?`, id)
	return err
}

// Clear 清空全部历史。
func (s *HistoryStore) Clear(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM query_history`)
	return err
}

// Close 关闭数据库。
func (s *HistoryStore) Close() error {
	return s.db.Close()
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// summarizeAttachments 只保留历史回看需要的 alias/type，不把文件路径写进 SQLite。
func summarizeAttachments(attachments []client.WorkerAttachment) []attachmentSummary {
	summaries := make([]attachmentSummary, 0, len(attachments))
	for _, attachment := range attachments {
		summaries = append(summaries, attachmentSummary{
			Alias: attachment.Alias,
			Type:  attachment.Type,
		})
	}
	return summaries
}

// redactForHistory 从即将入库的 SQL/错误文本中去掉已知敏感串：token、附件路径、允许的文件根目录。
// 这些值来自本次请求或本机配置，不进入历史库；未知形式的凭据仍需用户避免写进 SQL 字面量。
func redactForHistory(text string, cfg Config, attachments []client.WorkerAttachment) string {
	secrets := make([]string, 0, len(attachments)+len(cfg.AllowedFileRoots)+1)
	appendSecret := func(value string) {
		if value = strings.TrimSpace(value); value != "" {
			secrets = append(secrets, value)
		}
	}
	appendSecret(cfg.Token)
	for _, root := range cfg.AllowedFileRoots {
		appendSecret(root)
	}
	for _, attachment := range attachments {
		appendSecret(attachment.Path)
	}
	// 长串先替换，避免短串是长串前缀时残留片段。
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		text = strings.ReplaceAll(text, secret, "[已脱敏]")
	}
	return text
}
