import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// Vite 配置：开发态把 /api 代理到 Go 后端（默认 127.0.0.1:9080）。
// 生产构建产物输出到 dist/，由 Go 服务端直接托管。
export default defineConfig({
  plugins: [react()],
  server: {
    port: 15183,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:9080',
        changeOrigin: true,
      },
    },
  },
  build: {
    // 构建产物输出到 Go 包内嵌目录下，供 go:embed 打包进二进制
    outDir: '../internal/web/static/dist',
    emptyOutDir: true,
  },
})
