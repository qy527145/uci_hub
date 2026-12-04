import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { viteSingleFile } from 'vite-plugin-singlefile'

// `bun run dev` starts Vite with HMR; API + WS calls proxy to the Go gateway.
export default defineConfig({
  plugins: [react(), viteSingleFile()],
  build: {
    outDir: '../internal/gateway/webdist',
    emptyOutDir: true,
    assetsInlineLimit: 100_000_000,
    rollupOptions: { output: { inlineDynamicImports: true } },
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:11717',
      '/uci_net': { target: 'ws://127.0.0.1:11717', ws: true },
    },
  },
})
