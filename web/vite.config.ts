import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// 前端整体挂在 /lqs/ 前缀下，与同一服务器上的其他项目共存。
// 项目内导航用 hash（#query），服务器不需要 SPA history fallback。
// 开发态把 /lqs/api 原样代理到 Go 后端（默认 127.0.0.1:9080），前后端路径保持一致。
// 生产构建产物输出到 dist/，由 Go 服务端在 /lqs/ 路径下托管。
export default defineConfig({
  base: '/lqs/',
  plugins: [react()],
  server: {
    port: 15183,
    proxy: {
      '/lqs/api': {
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
