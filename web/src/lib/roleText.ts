import type { Translate } from '@/i18n/react'

/** An instance role in the console's language; a role this console does not know stays as sent. */
export function roleText(t: Translate, role: string): string {
  if (role === 'primary') return t('instance.header.role.primary')
  if (role === 'standby') return t('instance.header.role.standby')
  return role || t('instance.header.role.unknown')
}
