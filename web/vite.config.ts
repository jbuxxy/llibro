import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [svelte(), tailwindcss()],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    assetsInlineLimit: 0, // keep fonts as files so the browser caches them
    target: 'es2022',
  },
  server: {
    proxy: { '/api': 'http://127.0.0.1:3040' },
  },
})
