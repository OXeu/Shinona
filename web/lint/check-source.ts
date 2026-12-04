import { execFileSync } from 'node:child_process'
import { readFileSync, statSync } from 'node:fs'
import { extname, join } from 'node:path'
import process from 'node:process'
import { checkStylePolicy } from '../../.tmp/common/tools/style-policy.ts'

const root = join(import.meta.dirname, '..', '..')
const files = execFileSync('git', ['ls-files', '--cached', '--others', '--exclude-standard', '--deduplicate', '-z'], {
  cwd: root,
  encoding: 'utf8',
}).split('\0').filter(Boolean)
const errors: string[] = []
for (const file of files) {
  const path = join(root, file)
  if (!statSync(path, { throwIfNoEntry: false })?.isFile()) continue
  const extension = extname(file).toLowerCase()
  if (/^\.(?:mjs|cjs|mts|cts|jsx|tsx)$/u.test(extension)) {
    errors.push(`${file}: use .js or .ts for JavaScript and TypeScript source files`)
  }
  if (['.css', '.less', '.vue', '.ts'].includes(extension)) {
    errors.push(...checkStylePolicy(readFileSync(path, 'utf8'), file))
  }
}
if (errors.length) {
  process.stderr.write(errors.join('\n') + '\n')
  process.exitCode = 1
}
