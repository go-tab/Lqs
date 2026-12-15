package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func useTempHistory(t *testing.T) {
	t.Helper()
	t.Setenv("LQS_HISTORY_DB", filepath.Join(t.TempDir(), "history.sqlite3"))
}

func TestIndexPage(t *testing.T) {
	useTempHistory(t)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/lqs/", nil)
	Handler().ServeHTTP(recorder, request)

	// 未用 embed_frontend 标签时返回 503 构建提示；用了标签时返回 200 SPA。
	// 两种情况页面都应包含 "Lqs" 标识。
	if recorder.Code != http.StatusOK && recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /lqs/ 状态码 = %d，期望 200 或 503", recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "Lqs") {
		t.Fatal("首页应包含 Lqs 标识")
	}
}

func TestEngineStatusReadOnly(t *testing.T) {
	useTempHistory(t)
	handler := Handler()

	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/lqs/api/engine/status", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET engine/status = %d, want 200", get.Code)
	}
	var status struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.State != "stopped" {
		t.Fatalf("未启用引擎时 state = %q, want stopped", status.State)
	}

	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/lqs/api/engine/status", nil))
	if post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST engine/status = %d, want 405", post.Code)
	}
}

func TestQueryRejectsGetAndEmptySQL(t *testing.T) {
	useTempHistory(t)
	handler := Handler()

	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/lqs/api/query", nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /lqs/api/query 状态码 = %d，期望 405", get.Code)
	}

	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/lqs/api/query", strings.NewReader(`{"sql":"  "}`)))
	if post.Code != http.StatusBadRequest {
		t.Fatalf("空 SQL 状态码 = %d，期望 400", post.Code)
	}
}

func TestQueryRejectsRemoteQuackURI(t *testing.T) {
	useTempHistory(t)
	payload, err := json.Marshal(queryRequest{
		URI: "quack://example.com:9494",
		SQL: "SELECT 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/lqs/api/query", bytes.NewReader(payload))
	Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("远端 Quack 地址状态码 = %d，期望 400", recorder.Code)
	}
	var response queryResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.OK || !strings.Contains(response.Error, "本机") {
		t.Fatalf("应返回本机地址校验错误，实际 %+v", response)
	}
}
