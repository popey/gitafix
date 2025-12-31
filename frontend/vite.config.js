import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'

export default defineConfig({
  plugins: [svelte()],
  publicDir: 'static',
  server: {
    port: 8088,
    host: '0.0.0.0',
    allowedHosts: ['tessl8', 'tessl8.tail0bcf0.ts.net'],
    proxy: {
      '/api': {
        target: 'http://localhost:5010',
        changeOrigin: true
      }
    }
  },
  build: {
    outDir: 'dist'
  }
})
