import { defineConfig } from 'vite'

export default defineConfig({
  build: {
    outDir: '../internal/web/assets',
    assetsDir: 'assets',
    emptyOutDir: true,
  },
})
