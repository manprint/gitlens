export const DEFAULT_RANGE = '1h' as const
export const MAX_RANGE_MS = 30 * 24 * 60 * 60 * 1_000

export const RANGE_PRESETS = {
  '15m': { durationMs: 15 * 60 * 1_000, label: 'Last 15 minutes' },
  '1h': { durationMs: 60 * 60 * 1_000, label: 'Last hour' },
  '2h': { durationMs: 2 * 60 * 60 * 1_000, label: 'Last 2 hours' },
  '4h': { durationMs: 4 * 60 * 60 * 1_000, label: 'Last 4 hours' },
  '6h': { durationMs: 6 * 60 * 60 * 1_000, label: 'Last 6 hours' },
  '8h': { durationMs: 8 * 60 * 60 * 1_000, label: 'Last 8 hours' },
  '24h': { durationMs: 24 * 60 * 60 * 1_000, label: 'Last 24 hours' },
  '3d': { durationMs: 3 * 24 * 60 * 60 * 1_000, label: 'Last 3 days' },
  '7d': { durationMs: 7 * 24 * 60 * 60 * 1_000, label: 'Last 7 days' },
  '14d': { durationMs: 14 * 24 * 60 * 60 * 1_000, label: 'Last 14 days' },
  '30d': { durationMs: 30 * 24 * 60 * 60 * 1_000, label: 'Last 30 days' },
} as const

export type RangePreset = keyof typeof RANGE_PRESETS
export const RANGE_PRESET_ORDER: readonly RangePreset[] = [
  '15m',
  '1h',
  '2h',
  '4h',
  '6h',
  '8h',
  '24h',
  '3d',
  '7d',
  '14d',
  '30d',
]

export const STEP_LADDER = [
  { milliseconds: 15_000, value: '15s' },
  { milliseconds: 30_000, value: '30s' },
  { milliseconds: 60_000, value: '1m' },
  { milliseconds: 5 * 60_000, value: '5m' },
  { milliseconds: 15 * 60_000, value: '15m' },
  { milliseconds: 60 * 60_000, value: '1h' },
  { milliseconds: 6 * 60 * 60_000, value: '6h' },
  { milliseconds: 24 * 60 * 60_000, value: '1d' },
] as const

export interface RelativeTimeRange {
  from: Date
  to: Date
  kind: 'relative'
  label: string
  preset: RangePreset
}

export interface AbsoluteTimeRange {
  from: Date
  to: Date
  kind: 'absolute'
  label: string
}

export type TimeRange = RelativeTimeRange | AbsoluteTimeRange

export type ValidRelativeTimeRange = RelativeTimeRange & {
  valid: true
  fallback: false
}

export type ValidAbsoluteTimeRange = AbsoluteTimeRange & {
  valid: true
  fallback: false
}

export type ValidTimeRange = ValidRelativeTimeRange | ValidAbsoluteTimeRange

/** Why a range was refused; the console words it with `shell.range.reason.*`. */
export type TimeRangeReason =
  | 'combined'
  | 'fromRequired'
  | 'toRequired'
  | 'fromFormat'
  | 'toFormat'
  | 'order'
  | 'tooLong'
  | 'unknownPreset'

export type InvalidTimeRange = RelativeTimeRange & {
  valid: false
  fallback: true
  parameter: string
  reason: TimeRangeReason
}

export type TimeRangeResult = ValidTimeRange | InvalidTimeRange
export type RangeParams = URLSearchParams | Readonly<Record<string, string | undefined>>

const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/

function paramValue(params: RangeParams, key: string): string | null {
  if (params instanceof URLSearchParams) return params.get(key)
  return params[key] ?? null
}

function cloneDate(date: Date): Date {
  return new Date(date.getTime())
}

function checkedNow(now: Date): Date {
  if (!Number.isFinite(now.getTime())) throw new RangeError('now must be a valid Date')
  return cloneDate(now)
}

function relativeRange(preset: RangePreset, now: Date): ValidRelativeTimeRange {
  const end = checkedNow(now)
  const { durationMs, label } = RANGE_PRESETS[preset]
  return {
    fallback: false,
    from: new Date(end.getTime() - durationMs),
    kind: 'relative',
    label,
    preset,
    to: end,
    valid: true,
  }
}

function invalidRange(
  now: Date,
  parameter: string,
  reason: TimeRangeReason,
  defaultPreset: RangePreset,
): InvalidTimeRange {
  const fallback = relativeRange(defaultPreset, now)
  return { ...fallback, fallback: true, parameter, reason, valid: false }
}

function parseAbsolute(value: string): Date | null {
  if (!RFC3339.test(value)) return null
  const date = new Date(value)
  return Number.isFinite(date.getTime()) ? date : null
}

function absoluteRange(from: Date, to: Date): ValidAbsoluteTimeRange {
  return {
    fallback: false,
    from: cloneDate(from),
    kind: 'absolute',
    label: 'Custom range',
    to: cloneDate(to),
    valid: true,
  }
}

/**
 * The range the URL names. Without `range`, `from` and `to` it is
 * `defaultPreset` (the `defaultTimeRange` preference, 11.2); an invalid value
 * falls back to it too and says so.
 */
export function parseRange(
  params: RangeParams,
  now: Date,
  defaultPreset: RangePreset = DEFAULT_RANGE,
): TimeRangeResult {
  const fromValue = paramValue(params, 'from')
  const toValue = paramValue(params, 'to')
  const rangeValue = paramValue(params, 'range')

  if (fromValue !== null || toValue !== null) {
    if (rangeValue !== null) {
      return invalidRange(now, 'range', 'combined', defaultPreset)
    }
    if (fromValue === null) return invalidRange(now, 'from', 'fromRequired', defaultPreset)
    if (toValue === null) return invalidRange(now, 'to', 'toRequired', defaultPreset)

    const from = parseAbsolute(fromValue)
    if (!from) return invalidRange(now, 'from', 'fromFormat', defaultPreset)
    const to = parseAbsolute(toValue)
    if (!to) return invalidRange(now, 'to', 'toFormat', defaultPreset)
    if (from.getTime() > to.getTime()) {
      return invalidRange(now, 'from/to', 'order', defaultPreset)
    }
    if (to.getTime() - from.getTime() > MAX_RANGE_MS) {
      return invalidRange(now, 'from/to', 'tooLong', defaultPreset)
    }
    return absoluteRange(from, to)
  }

  if (rangeValue !== null) {
    if (!Object.hasOwn(RANGE_PRESETS, rangeValue)) {
      return invalidRange(now, 'range', 'unknownPreset', defaultPreset)
    }
    return relativeRange(rangeValue as RangePreset, now)
  }

  return relativeRange(defaultPreset, now)
}

/**
 * The window a query covers. A relative window is a span that ends at the
 * clock, so it is resolved when the request is sent rather than when the page
 * renders. A window taken from the render clock gave every render a new query
 * key, and each completed request started the next one, so the page polled
 * back to back. Keyed as a span, the key holds across polls and the refresh
 * interval is the only thing that moves the window.
 */
export type QueryWindow = { from: string; to: string } | { durationMs: number }

export function queryWindowOf(range: TimeRange): QueryWindow {
  if (range.kind === 'absolute') {
    return { from: range.from.toISOString(), to: range.to.toISOString() }
  }
  return { durationMs: range.to.getTime() - range.from.getTime() }
}

/** The query-key form of a window: the span for a relative one, the bounds otherwise. */
export function queryWindowKey(window: QueryWindow): string {
  return 'durationMs' in window ? `last:${window.durationMs}` : `${window.from}/${window.to}`
}

/** The bounds sent to the API. A relative window ends at the clock given here. */
export function resolveQueryWindow(
  window: QueryWindow,
  now = new Date(),
): { from: string; to: string } {
  if (!('durationMs' in window)) return window
  return {
    from: new Date(now.getTime() - window.durationMs).toISOString(),
    to: checkedNow(now).toISOString(),
  }
}

export function toParams(range: TimeRangeResult | TimeRange): URLSearchParams {
  if (range.kind === 'relative') return new URLSearchParams({ range: range.preset })
  return new URLSearchParams({ from: range.from.toISOString(), to: range.to.toISOString() })
}

export function chooseStep(from: Date, to: Date, maxPoints = 1_000): string {
  const span = Math.max(0, to.getTime() - from.getTime())
  const pointLimit = Number.isFinite(maxPoints) && maxPoints > 0 ? maxPoints : 1
  const lastStep = STEP_LADDER[STEP_LADDER.length - 1] ?? { milliseconds: 86_400_000, value: '1d' }
  return (STEP_LADDER.find(({ milliseconds }) => span / milliseconds <= pointLimit) ?? lastStep)
    .value
}

export function stepMilliseconds(step: string): number {
  return STEP_LADDER.find((candidate) => candidate.value === step)?.milliseconds ?? 0
}

/** The catalog key of a range's label: its preset, or the custom range. */
export function rangeLabelKey(
  range: Pick<RelativeTimeRange, 'kind' | 'preset'> | Pick<AbsoluteTimeRange, 'kind'>,
): `shell.range.${RangePreset}` | 'shell.range.custom' {
  return range.kind === 'relative' ? `shell.range.${range.preset}` : 'shell.range.custom'
}
