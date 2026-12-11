// Фронт программы vAuth: один на все платформы. Сборка — в platforms/app/web/dist, оттуда его
// вшивает Go (web.FS): окно отдаёт его Serve на компьютере и iOS, программа на 127.0.0.1 — на
// Android. Собирает build.js; при разработке API даёт запущенная программа (VAUTH_DEV — её адрес).
import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

const here = (p) => fileURLToPath(new URL(p, import.meta.url))

export default defineConfig({
  root: here('.'),
  base: '/',
  plugins: [vue()],
  resolve: { alias: { '@': here('./src') } },
  server: {
    port: 5180,
    strictPort: true,
    proxy: process.env.VAUTH_DEV ? { '/api': process.env.VAUTH_DEV } : {},
  },
  build: {
    outDir: here('../platforms/app/web/dist'),
    emptyOutDir: true,
    target: 'es2022',
    cssCodeSplit: false,
    rolldownOptions: {
      output: {
        codeSplitting: false,
        entryFileNames: 'assets/app-[hash].js',
        assetFileNames: 'assets/app-[hash][extname]',
      },
    },
  },
})
