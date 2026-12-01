import { t } from '../../shared/i18n'
import type { SessionSummary } from './sessionModels'

export type SessionAction = 'pin' | 'rename' | 'remove'

export function sessionTitle(session: SessionSummary) {
  return session.defaultTitle ? t('sessions.new') : session.title
}
