import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// 开发模式代理 API 与 SSE 到本机 hub；生产由 hub 二进制直接服务 dist。
export default defineConfig({
  plugins: [vue()],
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:8090',
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    chunkSizeWarningLimit: 600,
  },
})
