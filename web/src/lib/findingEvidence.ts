import { activeIntl, translate } from '@/i18n/store'

import { formatBytes, formatDuration, formatMilliseconds, formatTimestamp } from './format'

/*
 * The evidence of a finding as label and value a reader understands: units,
 * rounding, percentages and times in the console zone, not the raw JSON
 * (761.3274609999993, 0.42, a queryid rounded past 2^53).
 */

export interface EvidenceRow {
  /** The evidence key the advisor wrote, kept for the tooltip. */
  key: string
  label: string
  value: string
}

const LABELED = [
  'queryid',
  'baseline_ms',
  'observed_ms',
  'threshold_ms',
  'share',
  'bytes_per_call',
  'work_mem_bytes',
  'pg_temp_files_total',
  'read_ratio',
  'age_xids',
  'age',
  'dead_tuples',
  'rows',
  'waiting_pid',
  'root_blocker_pid',
  'wait_seconds',
  'holder_kind',
  'used_ratio',
  'idle_share',
  'failed_ratio',
  'bloat_ratio',
  'seq_scan_rate',
  'idx_scan_rate',
  'monitored_days',
  'history_days',
  'last_archived_age_seconds',
  'ready_files',
  'archiver_ready_files',
  'lag_bytes',
  'max_connections',
  'connections',
  'wal_keep_size_bytes',
  'max_wal_size_bytes',
  'wal_dir_bytes',
  'wal_dir_files',
  'table_bytes',
  'size_bytes',
  'last_value',
  'limit',
  'remaining',
  'count',
  'active_physical_slots',
  'age_days',
  'age_seconds',
  'apply_errors',
  'apply_errors_per_second',
  'archive_mode',
  'calls',
  'column',
  'columns',
  'conflicts_per_second',
  'constraint',
  'constraint_type',
  'covered_until',
  'data_type',
  'database',
  'default_partition',
  'default_version',
  'differs_on',
  'examples',
  'extended',
  'extension',
  'extensions',
  'function',
  'hidden',
  'identity',
  'indexes',
  'installed_version',
  'is_valid',
  'jobs',
  'language',
  'last_msg_receipt_at',
  'last_scan',
  'limit_seconds',
  'limit_source',
  'memory_bytes',
  'memory_source',
  'method',
  'metric',
  'min_calls',
  'missing_on',
  'observed',
  'observed_for_seconds',
  'observed_source',
  'owner',
  'owner_superuser',
  'peak_scan_rate',
  'pl_functions',
  'prefix',
  'problems',
  'public_execute',
  'ratio',
  'read_only_default',
  'referenced',
  'referenced_deletes',
  'replay_paused',
  'role',
  'sequence',
  'setting',
  'shared_buffers_bytes',
  'sibling_values',
  'skipped_tables',
  'slot_name',
  'spill_bytes_per_second',
  'srid',
  'srids',
  'standbys',
  'stats_reset',
  'subscription',
  'sync_errors_per_second',
  'table',
  'tables',
  'threshold',
  'track_functions',
  'trigger',
  'triggers',
  'type',
  'unindexed_total',
  'value',
  'window',
  'window_seconds',
  'workers',
  'xmin_holder',
] as const
type LabeledKey = (typeof LABELED)[number]
const LABELED_KEYS: ReadonlySet<string> = new Set(LABELED)

function evidenceLabel(key: string): string {
  return LABELED_KEYS.has(key) ? translate(`findings.evidence.${key as LabeledKey}`) : humanize(key)
}

// Ratios between 0 and 1 the advisor writes; shown as percentages.
const RATIO = /(^|_)(ratio|share)$/
// Rules whose `threshold` and `observed` are ratios, not counts.
const RATIO_THRESHOLD_RULES = new Set([
  'query.total_time_share',
  'query.cache_miss_high',
  'conn.idle_share_high',
  'conn.saturation',
  'txn.high_rollback_ratio',
  'table.bloat_high',
  'index.bloat_high',
  'sequence.exhaustion_risk',
])
const ISO_TIME = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/

function humanize(key: string): string {
  const words = key
    .replace(/_(ms|bytes|seconds|per_second)$/, '')
    .replace(/_/g, ' ')
    .trim()
  return words.charAt(0).toUpperCase() + words.slice(1)
}

const integer = () => new Intl.NumberFormat(activeIntl(), { maximumFractionDigits: 0 })
const decimal = () => new Intl.NumberFormat(activeIntl(), { maximumFractionDigits: 2 })
const percent = () =>
  new Intl.NumberFormat(activeIntl(), { style: 'percent', maximumFractionDigits: 1 })

function formatNumber(key: string, value: number, ruleId: string): string {
  if (key.endsWith('_ms')) return formatMilliseconds(value)
  if (key.endsWith('_bytes_per_second')) return `${formatBytes(value)}/s`
  if (key.endsWith('_bytes') || key === 'bytes_per_call') return formatBytes(value)
  if (key.endsWith('_seconds')) return formatDuration(value)
  if (key.endsWith('_per_second') || key.endsWith('_rate')) return `${decimal().format(value)}/s`
  if (
    RATIO.test(key) ||
    ((key === 'threshold' || key === 'observed') && RATIO_THRESHOLD_RULES.has(ruleId))
  ) {
    return percent().format(value)
  }
  return Number.isInteger(value) ? integer().format(value) : decimal().format(value)
}

function formatValue(key: string, value: unknown, ruleId: string): string {
  if (value === null || value === undefined || value === '') return '—'
  if (typeof value === 'number') return formatNumber(key, value, ruleId)
  if (typeof value === 'boolean')
    return translate(value ? 'findings.evidence.yes' : 'findings.evidence.no')
  if (typeof value === 'string') {
    if (ISO_TIME.test(value) && Number.isFinite(Date.parse(value))) return formatTimestamp(value)
    const number = Number(value)
    if (
      key !== 'queryid' &&
      value.trim() !== '' &&
      Number.isFinite(number) &&
      /_(ms|bytes)$/.test(key)
    ) {
      return formatNumber(key, number, ruleId)
    }
    return value
  }
  if (Array.isArray(value)) {
    return value
      .map((item) => (typeof item === 'number' ? String(item) : formatValue(key, item, ruleId)))
      .join(', ')
  }
  if (typeof value === 'object') {
    // An object such as the xmin holder reads as its fields: `Held by: backend; Identity: pid 42`.
    return Object.entries(value)
      .map(([name, field]) => `${fieldLabel(name)}: ${formatValue(name, field, ruleId)}`)
      .join('; ')
  }
  return ''
}

/** The label of a field inside an evidence value; an instance id stays as it is. */
function fieldLabel(name: string): string {
  return /^[a-z][a-z0-9_]*$/.test(name) ? evidenceLabel(name) : name
}

/**
 * The evidence rows of a finding, in the advisor's key order, without the keys
 * in `omit` (the queryid is shown with the statement, exact, from its name).
 */
export function evidenceRows(
  evidence: Record<string, unknown> | undefined,
  ruleId: string,
  omit: readonly string[] = [],
): EvidenceRow[] {
  return Object.entries(evidence ?? {})
    .filter(([key]) => !omit.includes(key))
    .map(([key, value]) => ({
      key,
      label: evidenceLabel(key),
      value: formatValue(key, value, ruleId),
    }))
}
