export function parseChatOpsIds(value: string): string[] {
  return [...new Set(value.split(/[,\r\n]/u).map(id => id.trim()).filter(Boolean))]
}
