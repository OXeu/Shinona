interface ChangeEntry {
  path: string
  status: string
}

interface ChangeFile extends ChangeEntry {
  kind: 'file'
  name: string
}

interface ChangeFolder {
  kind: 'folder'
  path: string
  name: string
  children: ChangeNode[]
  paths: string[]
}

type ChangeNode = ChangeFile | ChangeFolder

interface Directory {
  folders: Map<string, Directory>
  files: ChangeFile[]
}

function makeDirectory(): Directory {
  return { folders: new Map(), files: [] }
}

function compactFolder(name: string, directory: Directory, parent: string): ChangeFolder {
  while (directory.files.length === 0 && directory.folders.size === 1) {
    const [entry] = directory.folders
    if (!entry) break
    const [segment, child] = entry
    name += '/' + segment
    directory = child
  }
  const path = parent + name
  const children = sortedChildren(directory, path + '/')
  const paths = children.flatMap((child) => child.kind === 'folder' ? child.paths : [child.path])
  return { kind: 'folder', name, path, children, paths }
}

function sortedChildren(directory: Directory, parent: string): ChangeNode[] {
  const folders = Array.from(directory.folders, ([name, child]) => compactFolder(name, child, parent))
  folders.sort((a, b) => a.name.localeCompare(b.name))
  directory.files.sort((a, b) => a.name.localeCompare(b.name))
  return [...folders, ...directory.files]
}

export function buildWorkspaceChangeTree(entries: readonly ChangeEntry[]): ChangeNode[] {
  const root = makeDirectory()
  for (const { path, status } of entries) {
    const segments = path.split('/')
    const name = segments.pop() ?? ''
    let directory = root
    for (const segment of segments) {
      let child = directory.folders.get(segment)
      if (!child) {
        child = makeDirectory()
        directory.folders.set(segment, child)
      }
      directory = child
    }
    directory.files.push({ kind: 'file', path, name, status })
  }
  return sortedChildren(root, '')
}

export function flattenWorkspaceChangeTree(tree: readonly ChangeNode[], collapsed: ReadonlySet<string> = new Set()) {
  const visible: (ChangeNode & { depth: number })[] = []

  function visit(nodes: readonly ChangeNode[], depth: number) {
    for (const node of nodes) {
      visible.push({ ...node, depth })
      if (node.kind === 'folder' && !collapsed.has(node.path)) visit(node.children, depth + 1)
    }
  }

  visit(tree, 0)
  return visible
}
