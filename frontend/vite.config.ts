import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  build: { target: 'safari16', sourcemap: false, chunkSizeWarningLimit: 1000 },
  clearScreen: false,
})
