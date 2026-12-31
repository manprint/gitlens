import { useT } from '@/i18n/react'
import { isStandby } from '@/lib/standby'

/**
 * Which statistics a standby keeps itself (V-10): the pg_stat_* activity
 * counters are per server, while sizes, definitions, pg_class row estimates
 * and pg_stats arrive from the primary by WAL. One line on a standby's
 * statistics pages; nothing for any other role.
 */
export function StandbyStatsNote({ role }: { role: string | null | undefined }) {
  const t = useT()
  if (!isStandby(role)) return null
  const note = t('instance.standbyStats.note')
  return (
    <p
      className="bg-muted/40 truncate rounded-lg border px-4 py-2 text-sm min-[1600px]:px-3 min-[1600px]:py-0.5 min-[1600px]:text-xs"
      data-testid="standby-stats-note"
      role="note"
      title={note}
    >
      {note}
    </p>
  )
}
