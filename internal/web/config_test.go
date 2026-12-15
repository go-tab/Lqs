package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-tab/lqs/internal/service"
)

func newTestStore(t *testing.T) *ConfigStore {
	t.Helper()
	store := &ConfigStore{path: filepath.Join(t.TempDir(), "config.json")}
	return store
}

func TestConfigSaveAndTokenNotExposed(t *testing.T) {
	store := newTestStore(t)
	handler := HandlerWithStore(store, service.New(nil))

	update := configUpdate{
		URI:              "quack://127.0.0.1:9494",
		Token:            "secret-token",
		AllowedFileRoots: []string{"/data"},
		MaxRows:          123,
		TimeoutMS:        456,
	}
	body, _ := json.Marshal(update)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/lqs/api/config", bytes.NewReader(body)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("保存配置状态码 = %d，期望 200：%s", recorder.Code, recorder.Body.String())
	}

	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/lqs/api/config", nil))
	var view configView
	if err := json.Unmarshal(get.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.TokenSaved {
		t.Fatal("应标记 token 已保存")
	}
	if strings.Contains(get.Body.String(), "secret-token") {
		t.Fatal("GET /lqs/api/config 不得回显 token 明文")
	}
	if view.URI != update.URI || view.MaxRows != 123 || view.TimeoutMS != 456 {
		t.Fatalf("回读配置不符：%+v", view)
	}

	// 持久化后重新加载，token 仍可供服务端构造客户端使用。
	if got := store.Load().Token; got != "secret-token" {
		t.Fatalf("重新加载 token = %q，期望已保存值", got)
	}
}

func TestConfigUpdateKeepsTokenWhenBlank(t *testing.T) {
	store := newTestStore(t)
	if err := store.apply(configUpdate{URI: "quack://localhost:9494", Token: "keep-me"}); err != nil {
		t.Fatal(err)
	}
	if err := store.apply(configUpdate{URI: "quack://127.0.0.1:9494", Token: ""}); err != nil {
		t.Fatal(err)
	}
	if got := store.Load().Token; got != "keep-me" {
		t.Fatalf("空 token 应保留原值，实际 %q", got)
	}
	if err := store.apply(configUpdate{Token: "__CLEAR__"}); err != nil {
		t.Fatal(err)
	}
	if got := store.Load().Token; got != "" {
		t.Fatalf("__CLEAR__ 应清除 token，实际 %q", got)
	}
}

func TestQueryFallsBackToSavedConfig(t *testing.T) {
	store := newTestStore(t)
	if err := store.apply(configUpdate{
		URI:   "quack://example.com:9494", // 远端地址：若回退生效应被守卫拒绝
		Token: "saved",
	}); err != nil {
		t.Fatal(err)
	}
	handler := HandlerWithStore(store, service.New(nil))

	payload, _ := json.Marshal(queryRequest{SQL: "SELECT 1"}) // 不传 uri/token
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/lqs/api/query", bytes.NewReader(payload)))

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("查询状态码 = %d，期望 400（使用已保存的远端地址被拒）：%s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "只允许本机地址") {
		t.Fatalf("应使用已保存配置并报本机地址错误，实际 %s", recorder.Body.String())
	}
}
