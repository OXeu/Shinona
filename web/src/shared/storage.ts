export const storage = {
  get(key: string, fallback: string | null = null): string | null {
    try {
      return window.localStorage.getItem(key)
    } catch {
      return fallback
    }
  },

  set(key: string, value: string): boolean {
    try {
      window.localStorage.setItem(key, value)
      return true
    } catch {
      return false
    }
  },

  remove(key: string): boolean {
    try {
      window.localStorage.removeItem(key)
      return true
    } catch {
      return false
    }
  },
} as const
