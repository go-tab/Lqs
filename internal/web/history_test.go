package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-tab/lqs/client"
	"github.com/go-tab/lqs/internal/service"
)

type stubWorker struct {
	result *client.WorkerQueryResult
	err    error
}

func (w stubWorker) Query(_ context.Context, _ client.WorkerQueryRequest) (*client.WorkerQueryResult, error) {
	return w.result, w.err
}

func newTestHistory(t *testing.T) (*HistoryStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "history.sqlite3")
	t.Setenv("LQS_HISTORY_DB", path)
	store, err := NewHistoryStore()
	if err != nil {
		t.Fatalf("初始化历史库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, path
}

func TestHistoryStoreListDeleteClear(t *testing.T) {
	store, _ := newTestHistory(t)
	ctx := context.Background()
	attachments := summarizeAttachments([]client.WorkerAttachment{{
		Alias: "dataset", Type: "xlsx", Path: "/private/secret.xlsx",
	}})

	if err := store.Add(ctx, "SELECT 1", attachments, true, 1, false, 12, ""); err != nil {
		t.Fatal(err)
	}
	records, err := store.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("历史条数 = %d，期望 1", len(records))
	}
	record := records[0]
	if record.SQL != "SELECT 1" || !record.OK || record.RowCount != 1 || record.DurationMS != 12 {
		t.Fatalf("历史内容不符: %+v", record)
	}
	if summary := string(record.Attachments); !strings.Contains(summary, "dataset") || !strings.Contains(summary, "xlsx") {
		t.Fatalf("附件摘要应保留 alias/type，实际 %s", summary)
	} else if strings.Contains(summary, "/private/secret.xlsx") {
		t.Fatal("附件路径不得写入历史")
	}
	id := record.ID

	if err := store.Add(ctx, "SELECT 2", nil, false, 0, false, 3, "查询失败"); err != nil {
		t.Fatal(err)
	}
	records, err = store.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].SQL != "SELECT 2" || records[0].OK || records[0].Error != "查询失败" {
		t.Fatalf("应按最新顺序返回失败记录: %+v", records)
	}
	failedID := records[0].ID

	if err := store.Delete(ctx, failedID); err != nil {
		t.Fatal(err)
	}
	records, err = store.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != id {
		t.Fatalf("单条删除结果不符: %+v", records)
	}

	if err := store.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	records, err = store.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("清空后仍有 %d 条历史", len(records))
	}
}

func TestHistoryStoreKeepsLatest500(t *testing.T) {
	store, _ := newTestHistory(t)
	ctx := context.Background()
	for i := 0; i <= 500; i++ {
		if err := store.Add(ctx, fmt.Sprintf("SELECT %d", i), nil, true, 0, false, 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	records, err := store.List(ctx, 999)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 500 {
		t.Fatalf("保留条数 = %d，期望 500", len(records))
	}
	if records[0].SQL != "SELECT 500" {
		t.Fatalf("最新记录不符: %s", records[0].SQL)
	}
}

func TestRedactForHistory(t *testing.T) {
	cfg := Config{
		Token:            "token-abc",
		AllowedFileRoots: []string{"/data/private"},
	}
	attachments := []client.WorkerAttachment{{Alias: "ds", Type: "xlsx", Path: "/data/private/salary.xlsx"}}
	text := "SELECT * FROM ds -- token-abc /data/private/salary.xlsx"
	got := redactForHistory(text, cfg, attachments)
	for _, secret := range []string{"token-abc", "/data/private", "salary.xlsx"} {
		if strings.Contains(got, secret) {
			t.Fatalf("脱敏后仍包含 %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "[已脱敏]") {
		t.Fatalf("脱敏标记缺失: %s", got)
	}
}

func TestHandlerCreatesHistoryDBAutomatically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.sqlite3")
	t.Setenv("LQS_HISTORY_DB", path)

	Handler()

	if info, err := os.Stat(path); err != nil {
		t.Fatalf("启动 Web 应自动创建 SQLite 历史库: %v", err)
	} else if info.Size() == 0 {
		t.Fatal("历史库文件不应为空")
	}
}

func TestQueryHistoryAPIRecordsAndRedacts(t *testing.T) {
	configStore := newTestStore(t)
	history, path := newTestHistory(t)
	worker := stubWorker{result: &client.WorkerQueryResult{
		Columns: []string{"a"}, Rows: []map[string]any{{"a": 1}}, RowCount: 1, DurationMS: 7,
	}}
	handler := newHandler(configStore, service.New(func(service.Config) client.Worker { return worker }), history, nil)

	payload, err := json.Marshal(queryRequest{
		URI:             "quack://127.0.0.1:9494",
		Token:           "token-should-not-persist",
		AllowedFileRoot: []string{"/private/root"},
		SQL:             "SELECT a FROM dataset",
		Attachments: []client.WorkerAttachment{{
			Alias: "dataset", Type: "xlsx", Path: "/private/root/salary.xlsx",
		}},
		MaxRows: 10, TimeoutMS: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/lqs/api/query", bytes.NewReader(payload)))
	if post.Code != http.StatusOK {
		t.Fatalf("查询状态码 = %d，期望 200：%s", post.Code, post.Body.String())
	}

	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/lqs/api/history?limit=10", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("历史状态码 = %d，期望 200：%s", get.Code, get.Body.String())
	}
	var list historyListResponse
	if err := json.Unmarshal(get.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if !list.OK || len(list.Data) != 1 {
		t.Fatalf("历史列表不符: %+v", list)
	}
	record := list.Data[0]
	if !record.OK || record.SQL != "SELECT a FROM dataset" || record.RowCount != 1 {
		t.Fatalf("历史记录不符: %+v", record)
	}
	if summary := string(record.Attachments); !strings.Contains(summary, "dataset") || !strings.Contains(summary, "xlsx") {
		t.Fatalf("附件 alias/type 摘要缺失: %s", summary)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"token-should-not-persist", "/private/root", "salary.xlsx"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("SQLite 历史库中不应出现 %q", secret)
		}
	}
}

func TestQueryHistoryAPIRecordsFailure(t *testing.T) {
	history, _ := newTestHistory(t)
	worker := stubWorker{err: fmt.Errorf("执行失败 token=token-fail path=/private/root/x.xlsx")}
	handler := newHandler(newTestStore(t), service.New(func(service.Config) client.Worker { return worker }), history, nil)

	payload, _ := json.Marshal(queryRequest{
		SQL:             "SELECT bad",
		Token:           "token-fail",
		AllowedFileRoot: []string{"/private/root"},
		Attachments: []client.WorkerAttachment{{
			Alias: "x", Type: "xlsx", Path: "/private/root/x.xlsx",
		}},
	})
	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/lqs/api/query", bytes.NewReader(payload)))
	if post.Code != http.StatusBadGateway {
		t.Fatalf("失败查询状态码 = %d，期望 502：%s", post.Code, post.Body.String())
	}

	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/lqs/api/history", nil))
	var list historyListResponse
	if err := json.Unmarshal(get.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].OK {
		t.Fatalf("失败查询也应入历史: %+v", list.Data)
	}
	errorText := list.Data[0].Error
	if strings.Contains(errorText, "token-fail") || strings.Contains(errorText, "/private/root") {
		t.Fatalf("失败原因中的凭据/路径应脱敏: %s", errorText)
	}
	if !strings.Contains(errorText, "[已脱敏]") {
		t.Fatalf("脱敏标记缺失: %s", errorText)
	}
}

func TestHistoryDeleteAndClearAPI(t *testing.T) {
	history, _ := newTestHistory(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := history.Add(ctx, fmt.Sprintf("SELECT %d", i), nil, true, 0, false, 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	records, err := history.List(ctx, 10)
	if err != nil || len(records) != 2 {
		t.Fatalf("初始化历史失败: %v %+v", err, records)
	}
	handler := newHandler(newTestStore(t), service.New(nil), history, nil)

	remove := httptest.NewRecorder()
	handler.ServeHTTP(remove, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/lqs/api/history/%d", records[0].ID), nil))
	if remove.Code != http.StatusOK {
		t.Fatalf("删除单条状态码 = %d：%s", remove.Code, remove.Body.String())
	}
	clear := httptest.NewRecorder()
	handler.ServeHTTP(clear, httptest.NewRequest(http.MethodDelete, "/lqs/api/history", nil))
	if clear.Code != http.StatusOK {
		t.Fatalf("清空状态码 = %d：%s", clear.Code, clear.Body.String())
	}

	records, err = history.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("清空后仍有 %d 条历史", len(records))
	}

	badMethod := httptest.NewRecorder()
	handler.ServeHTTP(badMethod, httptest.NewRequest(http.MethodPost, "/lqs/api/history", nil))
	if badMethod.Code != http.StatusMethodNotAllowed {
		t.Fatalf("非法方法状态码 = %d，期望 405", badMethod.Code)
	}
}
