import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// Запросы /api проксируются на Go-бэкенд (backend/), см. backend/README.md
const apiProxy = { '/api': 'http://localhost:8080' }

// https://vite.dev/config/
export default defineConfig({
  plugins: [react()],
  server: { proxy: apiProxy },
  preview: { proxy: apiProxy },
})
