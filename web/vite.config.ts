import { fileURLToPath } from 'node:url'
import { centerConfig } from '@oxeu/center-common/tools/vite.ts'
import { defineConfig, loadEnv, mergeConfig } from 'vite-plus'
import { arrowFrame as arrowFramePlugin } from './arrow-frame-plugin.ts'
import { shinonaArchitecture } from './tools/spa-architecture.ts'

const root = fileURLToPath(new URL('..', import.meta.url))
const commonDir = fileURLToPath(new URL('../.tmp/common', import.meta.url))

export default defineConfig((config) => {
  const env = loadEnv(config.mode, root, ['SHINONA_ADDR', 'SHINONA_API_ORIGIN'])
  const api = {
    target: env.SHINONA_API_ORIGIN || `http://${env.SHINONA_ADDR || '127.0.0.1:8780'}`,
    changeOrigin: false,
  }
  const shared = centerConfig({
    mode: 'spa',
    commonDir,
    outDir: 'dist',
    extraPlugins: [arrowFramePlugin(), shinonaArchitecture()],
    testInclude: ['tests/**/*.test.ts'],
    lintIgnore: ['dist/**', 'src/features/sessions/wire/*_pb.ts'],
    proxy: {
      '/auth': api,
      '/api/v1': api,
      '/api/pin-agents': api,
      '/api/preview/v1': { ...api, ws: true },
      '/api/terminal/v1': api,
    },
  })(config)

  shared.plugins = shared.plugins?.filter((plugin) => !(plugin && 'name' in plugin && plugin.name === 'center-architecture'))
  return mergeConfig(shared, {
    cacheDir: '../.tmp/vite',
    build: {
      // The largest lazy-loaded syntax highlighter grammars are about 790 kB minified.
      chunkSizeWarningLimit: 800,
      rollupOptions: {
        output: {
          entryFileNames: 'assets/[name]-[hash].js',
          chunkFileNames: 'assets/[name]-[hash].js',
          assetFileNames: 'assets/[name]-[hash][extname]',
        },
      },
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
    server: { host: '127.0.0.1', strictPort: true },
    test: { environment: 'node' },
    lint: {
      rules: {
        // Polling and stream reads often await sequentially. UI and test code also
        // use scoped callbacks and sort or spread fresh collections intentionally.
        'no-await-in-loop': 'off',
        'no-shadow': 'off',
        'unicorn/consistent-function-scoping': 'off',
        'unicorn/no-array-sort': 'off',
        'oxc/no-map-spread': 'off',
      },
      overrides: [
        {
          files: ['lint/*.test.ts', 'tests/*.test.ts'],
          rules: {
            'center/no-inline-icons': 'off',
            'center/no-page-dom-access': 'off',
            'max-lines': 'off',
            'typescript/no-extraneous-class': 'off',
          },
        },
        {
          // Clipboard fallback, iframe isolation and overlay positioning use the DOM directly.
          files: [
            'arrow-frame-runtime.ts',
            'src/shared/clipboard.ts', 'src/shared/usePageWake.ts', 'src/shared/ui/arrowFrames.ts',
            'src/shared/ui/UiDropdown.vue', 'src/shared/ui/UiTooltip.vue',
            'src/features/sessions/ComposerConfigOptions.vue', 'src/features/sessions/useTurnActions.ts',
          ],
          rules: { 'center/no-page-dom-access': 'off' },
        },
        {
          files: [
            'src/features/sessions/sessionListPolling.ts', 'src/features/sessions/sessionListWorker.ts',
            'src/shared/ui/UiArrowView.vue',
          ],
          rules: { 'unicorn/prefer-add-event-listener': 'off' },
        },
        {
          files: ['src/features/terminal/terminalStream.ts'],
          rules: { 'no-unmodified-loop-condition': 'off' },
        },
      ],
    },
  })
})
