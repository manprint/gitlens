import type { AlertRule } from '@/api/alerts'
import { activeIntl, translate } from '@/i18n/store'

function number(value: number): string {
  return new Intl.NumberFormat(activeIntl(), { maximumFractionDigits: 4 }).format(value)
}

function percent(ratio: number): string {
  return `${number(Math.round(ratio * 10000) / 100)}%`
}

type Formatter = (threshold: number) => string

const seconds: Formatter = (threshold) =>
  translate('alerts.threshold.seconds', { n: number(threshold) })

const logLines: Formatter = (threshold) =>
  threshold === 0
    ? translate('alerts.threshold.anyLogLine')
    : translate('alerts.threshold.logLines', { n: number(threshold) })

/**
 * The threshold of each rule with its real unit, taken from the rule
 * definitions in internal/alert (built-in) and the seeded rows of alert_rules.
 */
const FORMATTERS: Readonly<Record<string, Formatter>> = {
  agent_down: () => translate('alerts.threshold.noReport'),
  check_failing: () => translate('alerts.threshold.failingCheck'),
  agent_buffer_full: () => translate('alerts.threshold.droppedSample'),
  cardinality_budget_exceeded: () => translate('alerts.threshold.droppedSeries'),
  clock_skew: seconds,
  'replica.lag_high': seconds,
  'replica.all_standbys_lagging': seconds,
  'replica.no_sync_standby': (threshold) =>
    translate('alerts.threshold.syncStandbys', { n: number(threshold) }),
  'replica.redundancy_reduced': (threshold) =>
    translate('alerts.threshold.missingStandbys', { n: number(threshold) }),
  'conn.near_max': (threshold) =>
    translate('alerts.threshold.connections', { n: percent(threshold) }),
  'conn.idle_in_transaction': seconds,
  'txn.long_running': seconds,
  'txn.wraparound_risk': (threshold) =>
    translate('alerts.threshold.transactions', { n: number(threshold) }),
  'txn.multixact_wraparound_risk': (threshold) =>
    translate('alerts.threshold.multixacts', { n: number(threshold) }),
  'db.deadlock_rate': (threshold) =>
    threshold === 0
      ? translate('alerts.threshold.anyDeadlock')
      : translate('alerts.threshold.deadlocks', { n: number(threshold) }),
  'archive.failing': (threshold) =>
    threshold === 0 ? translate('alerts.threshold.archive') : number(threshold),
  'disk.free_low': (threshold) => translate('alerts.threshold.diskFree', { n: percent(threshold) }),
  'log.panic': logLines,
  'log.corruption': logLines,
  'log.disk_full': logLines,
  'log.out_of_memory': logLines,
}

const EVENT_RULES = new Set([
  'instance_unreachable',
  'no_primary_in_cluster',
  'failover_detected',
  'split_brain_detected',
  'slot_inactive',
  'slot_lost',
])

/** The threshold of a rule in words and units; a rule raised by an event has none. */
export function thresholdText(rule: AlertRule): string {
  if (EVENT_RULES.has(rule.id)) return translate('alerts.threshold.event')
  if (rule.threshold === undefined) return '—'
  const format = FORMATTERS[rule.id]
  return format === undefined ? number(rule.threshold) : format(rule.threshold)
}
