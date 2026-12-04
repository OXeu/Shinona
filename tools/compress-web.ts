import { readdir, readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { promisify } from 'node:util'
import { brotliCompress, gzip } from 'node:zlib'

const encoders = [
  ['.gz', promisify(gzip)],
  ['.br', promisify(brotliCompress)],
] as const

async function compressDirectory(directory: string) {
  for (const entry of await readdir(directory, { withFileTypes: true })) {
    if (entry.name.startsWith('.')) continue
    const path = join(directory, entry.name)
    if (entry.isDirectory()) {
      await compressDirectory(path)
    } else if (/\.(?:html|m?js|css|svg|json|txt)$/u.test(entry.name)) {
      const source = await readFile(path)
      await Promise.all(encoders.map(async ([suffix, encode]) => {
        const compressed = await encode(source)
        if (compressed.length < source.length) await writeFile(path + suffix, compressed)
      }))
    }
  }
}

await compressDirectory('dist')
