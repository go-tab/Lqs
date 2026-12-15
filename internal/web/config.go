package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/go-tab/lqs/internal/service"
)

// Config 是 Web 壳层持久化的设置，直接复用统一服务层的配置类型。
type Config = service.Config

// DefaultConfig 给出首次启动的默认值。Quack 服务由 make serve-cli 起在本机 9494。
func DefaultConfig() Config {
	return service.DefaultConfig()
}

// ConfigStore 以 0600 权限把配置写到用户配置目录（os.UserConfigDir/lqs/config.json）。
// token 只保存在本地文件里，GET /lqs/api/config 不回显，避免浏览器与日志里出现明文。
type ConfigStore struct {
	mu   sync.RWMutex
	path string
}

// configPath 返回配置文件路径，可用 LQS_CONFIG 覆盖（便于测试与多实例）。
func configPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv("LQS_CONFIG")); override != "" {
		return override, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("定位用户配置目录失败: %w", err)
	}
	return filepath.Join(base, "lqs", "config.json"), nil
}

// NewConfigStore 读取已有配置；不存在时以默认值初始化（不立即写盘，等用户保存）。
func NewConfigStore() (*ConfigStore, error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	return &ConfigStore{path: path}, nil
}

// Load 返回配置副本。token 包含在返回值中，仅供服务端构造客户端使用，不会经 API 回显。
func (s *ConfigStore) Load() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	content, err := os.ReadFile(s.path)
	if err != nil {
		return DefaultConfig()
	}
	var cfg Config
	if err := json.Unmarshal(content, &cfg); err != nil {
		return DefaultConfig()
	}
	if strings.TrimSpace(cfg.URI) == "" {
		cfg.URI = DefaultConfig().URI
	}
	if cfg.MaxRows <= 0 {
		cfg.MaxRows = DefaultConfig().MaxRows
	}
	if cfg.TimeoutMS <= 0 {
		cfg.TimeoutMS = DefaultConfig().TimeoutMS
	}
	return cfg
}

// Save 写入配置，文件权限 0600 防止同机其他用户读取 token。
func (s *ConfigStore) Save(cfg Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(cfg.URI) == "" {
		return fmt.Errorf("Quack 地址不能为空")
	}
	if cfg.MaxRows <= 0 {
		cfg.MaxRows = DefaultConfig().MaxRows
	}
	if cfg.TimeoutMS <= 0 {
		cfg.TimeoutMS = DefaultConfig().TimeoutMS
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	content, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.path, append(content, '\n'), 0o600); err != nil {
		return fmt.Errorf("保存配置失败: %w", err)
	}
	return nil
}

// configView 是 GET /api/config 的返回体：token 只回显是否已保存，不回显明文。
type configView struct {
	URI              string   `json:"uri"`
	TokenSaved       bool     `json:"token_saved"`
	AllowedFileRoots []string `json:"allowed_file_roots"`
	MaxRows          int      `json:"max_rows"`
	TimeoutMS        int      `json:"timeout_ms"`
}

func (s *ConfigStore) view() configView {
	cfg := s.Load()
	if cfg.AllowedFileRoots == nil {
		cfg.AllowedFileRoots = []string{}
	}
	return configView{
		URI:              cfg.URI,
		TokenSaved:       strings.TrimSpace(cfg.Token) != "",
		AllowedFileRoots: cfg.AllowedFileRoots,
		MaxRows:          cfg.MaxRows,
		TimeoutMS:        cfg.TimeoutMS,
	}
}

// configUpdate 是 POST /lqs/api/config 的请求体。token 为空表示保留已保存的 token；
// 显式传 "__CLEAR__" 表示清除（不把明文 token 回显到前端也能做到删除）。
type configUpdate struct {
	URI              string   `json:"uri"`
	Token            string   `json:"token"`
	AllowedFileRoots []string `json:"allowed_file_roots"`
	MaxRows          int      `json:"max_rows"`
	TimeoutMS        int      `json:"timeout_ms"`
}

func (s *ConfigStore) apply(update configUpdate) error {
	cfg := s.Load()
	if strings.TrimSpace(update.URI) != "" {
		cfg.URI = strings.TrimSpace(update.URI)
	}
	switch update.Token {
	case "":
		// 保留原值
	case "__CLEAR__":
		cfg.Token = ""
	default:
		cfg.Token = update.Token
	}
	cfg.AllowedFileRoots = update.AllowedFileRoots
	if update.MaxRows > 0 {
		cfg.MaxRows = update.MaxRows
	}
	if update.TimeoutMS > 0 {
		cfg.TimeoutMS = update.TimeoutMS
	}
	return s.Save(cfg)
}
