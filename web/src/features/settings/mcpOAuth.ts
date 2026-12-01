export function navigateToOAuth(raw: string) {
  const url = new URL(raw)
  if (url.protocol !== 'https:' || url.username || url.password) {
    throw new Error('Invalid OAuth destination.')
  }
  location.assign(url.href)
}
