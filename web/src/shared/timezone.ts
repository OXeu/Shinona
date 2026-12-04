export function isTimeZone(value: string) {
  if (!value || /^[+-]/u.test(value)) return false
  try {
    return !!new Intl.DateTimeFormat('en', { timeZone: value }).resolvedOptions().timeZone
  } catch {
    return false
  }
}
