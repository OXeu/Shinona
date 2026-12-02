import { fileURLToPath } from 'node:url'
import vue from '@vitejs/plugin-vue'
import Icons from 'unplugin-icons/vite'
import { defineConfig, loadEnv } from 'vite'
import { arrowFrame } from './arrow-frame-plugin.ts'

const root = fileURLToPath(new URL('..', import.meta.url))

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, root, ['SHINONA_ADDR', 'SHINONA_API_ORIGIN'])
  const api = {
    target: env.SHINONA_API_ORIGIN || `http://${env.SHINONA_ADDR || '127.0.0.1:8780'}`,
    changeOrigin: false,
  }
  return {
    plugins: [vue(), Icons({ compiler: 'vue3', scale: 1 }), arrowFrame()],
    build: {
      // The largest lazy-loaded syntax highlighter grammars are about 790 kB minified.
      chunkSizeWarningLimit: 800,
    },
    resolve: {
      alias: {
        // The package exports the element definition as a side effect only from
        // its bundled module path, not from a public entry point.
        '@pierre/diffs/web-components': fileURLToPath(
          new URL('./node_modules/@pierre/diffs/dist/components/web-components.js', import.meta.url),
        ),
      },
    },
    server: {
      host: '127.0.0.1',
      strictPort: true,
      proxy: {
        '/auth': api,
        '/api/v1': api,
        '/api/pin-agents': api,
        '/api/preview/v1': { ...api, ws: true },
        '/api/terminal/v1': api,
      },
    },
  }
})
