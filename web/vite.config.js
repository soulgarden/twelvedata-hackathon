import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  base: '/',
  // Keep the embedded app compatible with a self-only content security policy.
  build: { assetsInlineLimit: 0 },
  server: { proxy: { '/users/': 'http://127.0.0.1:18080' } },
})
