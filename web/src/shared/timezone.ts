export function isTimeZone(value: string) {
  if (!value || /^[+-]/u.test(value)) return false
  try {
    new Intl.DateTimeFormat('en', { timeZone: value })
    return true
  } catch {
    return false
  }
}
