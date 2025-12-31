import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'

export default defineConfig({
  plugins: [svelte()],
  publicDir: 'static',
  server: {
    hmr: {
        host: 'bugswipe.popey.com',
        protocol: 'wss',
        clientPort: 443,
      },
    port: 8088,
    host: '0.0.0.0',
    allowedHosts: ['bugswipe.popey.com'],
    proxy: {
      '/api': {
        target: 'http://backend:5015',
        changeOrigin: true
      }
    }
  },
  build: {
    outDir: 'dist'
  }
})
