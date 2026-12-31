import { describe, expect, it } from 'vitest'

import type { Schemas } from '@/api/types'
import {
  durabilitySeverity,
  isPendingRestart,
  isRedactedArchiveCommand,
  normalizeSettingValue,
  settingDisplayValue,
} from './settings'

const setting = (overrides: Partial<Schemas['Setting']> = {}): Schemas['Setting'] => ({
  name: 'fsync',
  value: 'on',
  unit: '',
  source: 'postgresql.conf',
  context: 'postmaster',
  pending_restart: 'false',
  first_seen: '2026-08-28T12:00:00Z',
  last_seen: '2026-08-28T12:00:00Z',
  changed_at: '2026-08-28T12:00:00Z',
  ...overrides,
})

describe('settings helpers', () => {
  it('UI-INST-040 normalises byte and time units', () => {
    expect(normalizeSettingValue('64', 'MB')).toBe('64.0 MiB')
    expect(normalizeSettingValue('500', 'ms')).toBe('0.5s')
    expect(normalizeSettingValue('5', 'min')).toBe('5m')
    expect(normalizeSettingValue('on', '')).toBe('on')
    // wal_segment_size and track_activity_query_size are stored in bytes.
    expect(normalizeSettingValue('16777216', 'B')).toBe('16.0 MiB')
  })

  it('WD-06 shows the -1 sentinel as stored, not as a negative size or duration', () => {
    expect(normalizeSettingValue('-1', 'kB')).toBe('-1 kB')
    expect(normalizeSettingValue('-1', 'MB')).toBe('-1 MB')
    expect(normalizeSettingValue('-1', 'ms')).toBe('-1 ms')
  })

  it.each([
    ['temp_file_limit', '-1', 'kB', '-1 kB (no limit)'],
    ['max_slot_wal_keep_size', '-1', 'MB', '-1 MB (no limit)'],
    ['temp_file_limit', '1024', 'kB', '1.0 MiB'],
    ['autovacuum_work_mem', '-1', 'kB', '-1 kB'],
  ])(
    'WU-12 labels -1 as no limit only where it means that: %s = %s %s',
    (name, value, unit, expected) => {
      expect(settingDisplayValue(setting({ name, unit, value }))).toBe(expected)
    },
  )

  it('UI-INST-041 flags pending restart settings', () => {
    expect(isPendingRestart(setting({ pending_restart: 'true' }))).toBe(true)
    expect(isPendingRestart(setting({ pending_restart: 'false' }))).toBe(false)
  })

  it('UI-INST-042 detects redacted archive commands', () => {
    expect(
      isRedactedArchiveCommand(
        setting({ name: 'archive_command', value: 'wal-g wal-push %p [redacted]' }),
      ),
    ).toBe(true)
    expect(isRedactedArchiveCommand(setting({ name: 'archive_command', value: 'copy %p' }))).toBe(
      false,
    )
  })

  it('UI-INST-043 marks fsync off as critical', () => {
    expect(durabilitySeverity(setting({ name: 'fsync', value: 'off' }))).toBe('critical')
    expect(durabilitySeverity(setting({ name: 'archive_mode', value: 'off' }))).toBe('warning')
  })
})
