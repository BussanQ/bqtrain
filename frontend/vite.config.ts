import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { labels } from './ui-labels.mjs'
import { buildSync } from 'esbuild'

export default defineConfig({
  plugins: [
    labels(),
    vue(),
    {
      name: 'bqtrain-preview-runtime',
      generateBundle() {
        const { outputFiles } = buildSync({
          stdin: {
            contents: "window.React=require('react');window.ReactDOM=require('react-dom/client');",
            resolveDir: process.cwd(),
          },
          write: false,
          bundle: true,
          minify: true,
          format: 'iife',
          target: 'es2020',
          define: { 'process.env.NODE_ENV': '"production"' },
        })
        this.emitFile({ type: 'asset', fileName: 'assets/preview-runtime.js', source: outputFiles[0].contents })
      },
    },
  ],
  build: { target: 'safari16', sourcemap: false, chunkSizeWarningLimit: 1000 },
  clearScreen: false,
})
