import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

// Dev: run the Go controller on :7800 (self-signed TLS) and proxy API + WebSocket to it.
const target = process.env.KITEPANEL_API ?? 'https://127.0.0.1:7800'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    port: 5173,
    proxy: {
      '/api': { target, secure: false, ws: true, changeOrigin: false },
      '/mcp': { target, secure: false, changeOrigin: false },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
    chunkSizeWarningLimit: 400,
  },
})
