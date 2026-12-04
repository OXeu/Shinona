import { execFileSync } from 'node:child_process'
import { checkArchitecture } from '@oxeu/center-common/tools/lint-architecture.ts'
import type { Plugin } from 'vite-plus'

// The shared page loader replaces its route component whenever the URL path changes.
// Shinona keeps one shell and workbench alive while switching between sessions.
// The shared checks still protect document navigation and the rest of the SPA.
const existingAdapters = {
  'require-router-pinia-bootstrap': new Set(['src/app/main.ts', 'src/app/router.ts']),
  'pinia-no-storage-state': new Set(['src/shared/storage.ts']),
  'pinia-shared-state': new Set([
    'src/features/sessions/composerPreferences.ts',
    'src/shared/formatters.ts',
    'src/shared/i18n/index.ts',
  ]),
} as const

export function shinonaArchitecture(): Plugin {
  function check() {
    const root = import.meta.dirname + '/..'
    const paths = execFileSync('git', ['ls-files', '--cached', '--others', '--exclude-standard', '--deduplicate', '-z'], {
      cwd: root,
      encoding: 'utf8',
    }).split('\0').filter(Boolean)
    const errors = checkArchitecture(root, paths, 'spa').filter((issue) => {
      const [file] = issue.split(':')
      return !Object.entries(existingAdapters).some(([rule, files]) => files.has(file ?? '') && issue.includes(`: ${rule}:`))
    })
    if (errors.length) throw new Error(errors.join('\n'))
  }
  return { name: 'shinona-spa-architecture', buildStart: check, handleHotUpdate: check }
}
