import assert from 'node:assert/strict'
import test from 'node:test'

import { buildWorkspaceChangeTree, flattenWorkspaceChangeTree } from '../src/features/workspace/workspaceChangeTree.ts'

test('empty changes produce an empty tree and no visible rows', () => {
  const tree = buildWorkspaceChangeTree([])
  assert.deepEqual(tree, [])
  assert.deepEqual(flattenWorkspaceChangeTree(tree), [])
})

test('compacts single-folder chains and sorts folders before files at each level', () => {
  const tree = buildWorkspaceChangeTree([
    { path: 'a.txt', status: 'D' },
    { path: 'web/src/features/sessions/z.vue', status: 'M' },
    { path: 'web/src/features/sessions/b/z.ts', status: '??' },
    { path: 'web/src/features/sessions/a/y.ts', status: 'A' },
    { path: 'web/src/features/sessions/a.ts', status: 'M' },
    { path: 'docs/guide.md', status: 'A' },
  ])

  const rows = flattenWorkspaceChangeTree(tree)
  assert.deepEqual(rows.map(({ kind, name, depth }) => [kind, name, depth]), [
    ['folder', 'docs', 0],
    ['file', 'guide.md', 1],
    ['folder', 'web/src/features/sessions', 0],
    ['folder', 'a', 1],
    ['file', 'y.ts', 2],
    ['folder', 'b', 1],
    ['file', 'z.ts', 2],
    ['file', 'a.ts', 1],
    ['file', 'z.vue', 1],
    ['file', 'a.txt', 0],
  ])
  assert.deepEqual(rows[2].paths, [
    'web/src/features/sessions/a/y.ts',
    'web/src/features/sessions/b/z.ts',
    'web/src/features/sessions/a.ts',
    'web/src/features/sessions/z.vue',
  ])
})

test('folding a folder hides its rows while keeping descendant paths available for selection', () => {
  const tree = buildWorkspaceChangeTree([
    { path: 'src/feature/new.ts', status: '??' },
    { path: 'src/feature/old.ts', status: 'D' },
    { path: 'src/index.ts', status: 'M' },
    { path: 'README.md', status: 'M' },
  ])
  const collapsed = new Set(['src', 'src/feature'])
  const closed = flattenWorkspaceChangeTree(tree, collapsed)
  assert.deepEqual(closed.map(({ path }) => path), ['src', 'README.md'])
  assert.deepEqual(closed[0].paths, ['src/feature/new.ts', 'src/feature/old.ts', 'src/index.ts'])

  collapsed.delete('src')
  const reopened = flattenWorkspaceChangeTree(tree, collapsed)
  assert.deepEqual(reopened.map(({ path }) => path), ['src', 'src/feature', 'src/index.ts', 'README.md'])
  assert.deepEqual(reopened[1].paths, ['src/feature/new.ts', 'src/feature/old.ts'])

  collapsed.delete('src/feature')
  assert.deepEqual(flattenWorkspaceChangeTree(tree, collapsed).filter(({ kind }) => kind === 'file').map(({ status }) => status), [
    '??', 'D', 'M', 'M',
  ])
})

test('keeps a removed file distinct from a new folder at the same path', () => {
  const tree = buildWorkspaceChangeTree([
    { path: 'docs', status: 'D' },
    { path: 'docs/新 guide.md', status: '??' },
  ])

  assert.deepEqual(flattenWorkspaceChangeTree(tree), [
    {
      kind: 'folder', name: 'docs', path: 'docs', depth: 0,
      children: [{ kind: 'file', name: '新 guide.md', path: 'docs/新 guide.md', status: '??' }],
      paths: ['docs/新 guide.md'],
    },
    { kind: 'file', name: '新 guide.md', path: 'docs/新 guide.md', status: '??', depth: 1 },
    { kind: 'file', name: 'docs', path: 'docs', status: 'D', depth: 0 },
  ])
})
