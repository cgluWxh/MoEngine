import { cpSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { compression } from 'vite-plugin-compression2'

// 产物直接放进 Go 的 embed 目录（见 core/internal/console/web.go）。
const outDir = resolve(import.meta.dirname, '../core/internal/console/webdist')

// vite 构建前会清空输出目录；目录里的占位文件要保留（没构建时 go build 也要能通过）。
const keepPlaceholder = (): Plugin => ({
  name: 'keep-placeholder',
  closeBundle() {
    writeFileSync(resolve(outDir, '.gitkeep'), '')
    for (const asset of ['cmaps', 'standard_fonts', 'LICENSE']) {
      cpSync(
        resolve(import.meta.dirname, 'node_modules/pdfjs-dist', asset),
        resolve(outDir, 'pdf', asset),
        {
          recursive: true,
        },
      )
    }
  },
})

// 本地开发：yarn dev 起 Vite，/api 等转给本机的 moe-core。core 按 Host 分发、并检查写请求的 Origin，
// 所以代理要把两者都改成平台地址。MOE_DEV_TARGET / MOE_DEV_HOST 可以改。
const target = process.env.MOE_DEV_TARGET ?? 'http://127.0.0.1:4532'
const platformHost = process.env.MOE_DEV_HOST ?? 'app.core.localhost:4532'
const proxy = {
  target,
  changeOrigin: false,
  headers: { Host: platformHost, Origin: `http://${platformHost}` },
}

export default defineConfig({
  base: '/console/',
  plugins: [
    react(),
    tailwindcss(),
    compression({ algorithms: ['gzip'], threshold: 1024, include: /\.(js|css|html|svg|json)$/ }),
    keepPlaceholder(),
  ],
  resolve: { alias: { '@': resolve(import.meta.dirname, 'src') } },
  build: {
    outDir,
    emptyOutDir: true,
    sourcemap: false,
    target: 'es2022',
    chunkSizeWarningLimit: 600,
  },
  server: {
    port: 5173,
    proxy: {
      '/api': proxy,
      '/login': proxy,
      '/logout': proxy,
      '/auth': proxy,
      '/console/sw.js': proxy,
      '/console/manifest.webmanifest': proxy,
      '/console/maskable-icon.png': proxy,
    },
  },
})
