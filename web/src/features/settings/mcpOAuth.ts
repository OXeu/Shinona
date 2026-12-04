import { navigateDocument } from '@oxeu/center-common/ui/navigation.ts'

export function navigateToOAuth(raw: string) {
  const url = new URL(raw)
  if (url.protocol !== 'https:' || url.username || url.password) {
    throw new Error('Invalid OAuth destination.')
  }
  const destination = { redirect: url.href }
  navigateDocument(destination.redirect, 'Authorize the MCP server via its provider')
}
