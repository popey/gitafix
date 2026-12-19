import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'

export default defineConfig({
  plugins: [svelte()],
  publicDir: 'static',
  server: {
    port: 8088,
    host: '127.0.0.1',
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:5010',
        changeOrigin: true
      }
    }
  },
  build: {
    outDir: 'dist'
  }
})
