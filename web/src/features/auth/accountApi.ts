import { requestJSON } from '../../shared/http'
import type { AuthSession, User } from './authStore'

interface ProfileUpdate {
  name: string
  avatar?: string
  removeAvatar?: boolean
}

interface AccountPage {
  users: User[]
  total: number
  limit: number
}

type AccessChange = { admin: boolean } | { disabled: boolean }

export const accountApi = {
  updateProfile: (profile: ProfileUpdate) => requestJSON<AuthSession>('/auth/account/profile', profile),
  listUsers: (search: string, offset: number, signal: AbortSignal) => {
    const query = new URLSearchParams({ search, offset: String(offset) })
    return requestJSON<AccountPage>('/auth/admin/users?' + query.toString(), undefined, signal)
  },
  updateAccess: (id: string, change: AccessChange) =>
    requestJSON<User>('/auth/admin/users/' + encodeURIComponent(id) + '/access', change),
  deleteUser: (id: string) => requestJSON<void>('/auth/admin/users/' + encodeURIComponent(id) + '/delete', {}),
} as const
