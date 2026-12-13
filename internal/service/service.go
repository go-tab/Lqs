// Package service 是 Lqs 的统一应用服务层：Web 控制台与 CLI 子命令都通过它执行查询，
// 不直接构造具体引擎客户端。更换底层引擎只需替换 WorkerFactory，调用方不变。
package service

import (
	"context"
	"fmt"

	"github.com/go-tab/lqs/client"
)

// Config 是查询服务的连接配置。Web 壳层负责持久化，CLI 可从命令行参数构造。
type Config struct {
	URI              string   `json:"uri"`
	Token            string   `json:"token,omitempty"`
	AllowedFileRoots []string `json:"allowed_file_roots,omitempty"`
	MaxRows          int      `json:"max_rows,omitempty"`
	TimeoutMS        int      `json:"timeout_ms,omitempty"`
}

// DefaultConfig 给出首次使用的默认值：本机 Quack 服务与常用上限。
func DefaultConfig() Config {
	return Config{
		URI:       "quack://localhost:9494",
		MaxRows:   5000,
		TimeoutMS: 30000,
	}
}

// WorkerFactory 按配置构造一个引擎适配器。当前实现返回 QuackClient；
// 未来可替换为其他 Worker 实现而不影响 Web/CLI。
type WorkerFactory func(cfg Config) client.Worker

// DefaultWorkerFactory 用纯 Go 的 QuackClient 作为默认引擎适配器。
func DefaultWorkerFactory(cfg Config) client.Worker {
	return &client.QuackClient{
		URI:              cfg.URI,
		Token:            cfg.Token,
		AllowedFileRoots: cfg.AllowedFileRoots,
	}
}

// QueryService 是 Web 与 CLI 共用的只读查询入口。
type QueryService struct {
	newWorker WorkerFactory
}

// New 构造查询服务；factory 为空时用 QuackClient。
func New(factory WorkerFactory) *QueryService {
	if factory == nil {
		factory = DefaultWorkerFactory
	}
	return &QueryService{newWorker: factory}
}

// Query 执行一次只读查询。请求里未指定的行数/超时回退到连接配置。
func (s *QueryService) Query(ctx context.Context, cfg Config, req client.WorkerQueryRequest) (*client.WorkerQueryResult, error) {
	if req.MaxRows <= 0 {
		req.MaxRows = cfg.MaxRows
	}
	if req.TimeoutMS <= 0 {
		req.TimeoutMS = cfg.TimeoutMS
	}
	worker := s.newWorker(cfg)
	if worker == nil {
		return nil, fmt.Errorf("查询服务未配置引擎适配器")
	}
	return worker.Query(ctx, req)
}
