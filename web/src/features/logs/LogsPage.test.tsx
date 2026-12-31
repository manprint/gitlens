import { fireEvent, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { refreshLocale, setServerLanguage } from '@/i18n/store'
import { renderWithProviders } from '@/test/render'

const mocks = vi.hoisted(() => ({ logs: vi.fn(), classes: vi.fn(), session: vi.fn() }))

vi.mock('@/api/queries', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/queries')>()),
  useLogs: mocks.logs,
  useLogClasses: mocks.classes,
  useSession: mocks.session,
}))

import { LogsPage } from './LogsPage'

const INSTANCE = '22222222-2222-2222-2222-222222222222'

function result(data: unknown) {
  return { data, isPending: false, isError: false, error: null, refetch: vi.fn() }
}

const deadlock = {
  ts: '2026-11-21T10:00:00Z',
  class: 'lock.deadlock',
  severity: 'ERROR',
  sqlstate: '40P01',
  datname: 'app',
  usename: 'web',
  application_name: 'api',
  pid: 4242,
  queryid: '-7',
  message: 'deadlock detected',
  extra: { detail: 'Process 4242 waits for ShareLock', statement: 'UPDATE t SET v = 1' },
  trace_id: null,
}

function render(route = `/instances/${INSTANCE}/logs`) {
  return renderWithProviders(<LogsPage instanceId={INSTANCE} />, { route })
}

beforeEach(() => {
  vi.useRealTimers()
  mocks.logs.mockReset()
  mocks.classes.mockReset()
  mocks.session.mockReset()
  mocks.session.mockReturnValue(result({ authenticated: true }))
})

afterEach(async () => {
  await setServerLanguage(undefined)
  await refreshLocale()
})

describe('LogsPage', () => {
  it('UI-PGL-001 renders the rows and the class summary', async () => {
    mocks.logs.mockReturnValue(result([deadlock]))
    mocks.classes.mockReturnValue(
      result([{ class: 'lock.deadlock', count: 3, last_ts: '2026-11-21T10:00:00Z' }]),
    )
    render()
    expect(await screen.findByRole('heading', { name: 'PostgreSQL logs' })).toBeInTheDocument()
    const summary = screen.getByRole('list', { name: 'Log classes' })
    expect(
      within(summary).getByRole('button', { name: 'lock.deadlock: 3 lines' }),
    ).toBeInTheDocument()
    const row = screen.getByTestId('log-row')
    expect(within(row).getByText('deadlock detected')).toBeInTheDocument()
    expect(within(row).getByText('ERROR')).toBeInTheDocument()
    expect(within(row).getByRole('link', { name: 'Open the query' })).toHaveAttribute(
      'href',
      `/instances/${INSTANCE}/queries/-7`,
    )
    fireEvent.click(within(row).getByRole('button', { name: 'Show the detail of this line' }))
    const detail = screen.getByTestId('log-row-detail')
    expect(within(detail).getByText('Process 4242 waits for ShareLock')).toBeInTheDocument()
    expect(within(detail).getByText('UPDATE t SET v = 1')).toBeInTheDocument()
    expect(within(detail).getByText('40P01')).toBeInTheDocument()
  })

  it('UI-QTAG-003 a trace id links to the tracing tool, else shows text and copy', async () => {
    const trace = '4bf92f3577b34da6a3ce929d0e0e4736'
    mocks.logs.mockReturnValue(result([{ ...deadlock, trace_id: trace }]))
    mocks.classes.mockReturnValue(result([]))
    mocks.session.mockReturnValue(
      result({
        authenticated: true,
        trace_url_template: 'https://tracing.example.com/trace/{trace_id}',
      }),
    )
    const first = render()
    const link = await within(await screen.findByTestId('log-row')).findByRole('link', {
      name: `Open trace ${trace} in the tracing tool`,
    })
    expect(link).toHaveAttribute('href', `https://tracing.example.com/trace/${trace}`)
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveTextContent('4bf92f35')
    first.unmount()

    mocks.session.mockReturnValue(result({ authenticated: true }))
    render()
    const row = await screen.findByTestId('log-row')
    expect(within(row).queryByRole('link', { name: /Open trace/ })).toBeNull()
    expect(within(row).getByText('4bf92f35')).toBeInTheDocument()
    expect(within(row).getByRole('button', { name: /Copy/ })).toBeInTheDocument()
  })

  it('UI-PGL-002 a class filter sends class=', async () => {
    mocks.logs.mockReturnValue(result([deadlock]))
    mocks.classes.mockReturnValue(
      result([{ class: 'lock.deadlock', count: 3, last_ts: '2026-11-21T10:00:00Z' }]),
    )
    render()
    expect(mocks.logs).toHaveBeenLastCalledWith(
      { instance_id: INSTANCE, limit: 100 },
      expect.anything(),
    )
    fireEvent.click(await screen.findByRole('button', { name: 'lock.deadlock: 3 lines' }))
    expect(mocks.logs).toHaveBeenLastCalledWith(
      { instance_id: INSTANCE, limit: 100, class: 'lock.deadlock' },
      expect.anything(),
    )
    fireEvent.change(screen.getByRole('combobox', { name: 'Severity' }), {
      target: { value: 'ERROR' },
    })
    expect(mocks.logs).toHaveBeenLastCalledWith(
      { instance_id: INSTANCE, limit: 100, class: 'lock.deadlock', severity: 'ERROR' },
      expect.anything(),
    )
  })

  it('UI-PGL-003 the empty state names the settings', async () => {
    mocks.logs.mockReturnValue(result([]))
    mocks.classes.mockReturnValue(result([]))
    render()
    const text = (await screen.findByText(/checks\.logs\.enabled/)).textContent ?? ''
    expect(text).toContain('logging_collector = on')
    expect(text).toContain('log_destination = jsonlog')
  })

  it('a page past the oldest line leads back to the newest', async () => {
    mocks.logs.mockReturnValue(result([]))
    mocks.classes.mockReturnValue(
      result([{ class: 'lock.deadlock', count: 1, last_ts: '2026-11-21T10:00:00Z' }]),
    )
    render(`/instances/${INSTANCE}/logs?before=2026-11-21T09%3A00%3A00Z`)
    fireEvent.click(await screen.findByRole('button', { name: 'Newest lines' }))
    expect(mocks.logs).toHaveBeenLastCalledWith(
      { instance_id: INSTANCE, limit: 100 },
      expect.anything(),
    )
  })

  it('a page longer than the limit still pages back, and an open line survives a poll', async () => {
    const lines = Array.from({ length: 101 }, (_, index) => ({ ...deadlock, pid: index }))
    mocks.logs.mockReturnValue(result(lines))
    mocks.classes.mockReturnValue(result([]))
    render()
    expect(await screen.findByRole('button', { name: 'Older lines' })).toBeInTheDocument()
    fireEvent.click(screen.getAllByRole('button', { name: 'Show the detail of this line' })[0]!)
    mocks.logs.mockReturnValue(result([{ ...deadlock, message: 'a newer line' }, ...lines]))
    fireEvent.change(screen.getByRole('combobox', { name: 'Severity' }), {
      target: { value: 'ERROR' },
    })
    expect(screen.getByText('a newer line')).toBeInTheDocument()
    expect(screen.getByTestId('log-row-detail')).toBeInTheDocument()
  })

  it('UI-PGL-004 reads in Italian', async () => {
    await setServerLanguage('it')
    mocks.logs.mockReturnValue(result([deadlock]))
    mocks.classes.mockReturnValue(
      result([{ class: 'lock.deadlock', count: 1, last_ts: '2026-11-21T10:00:00Z' }]),
    )
    render()
    expect(await screen.findByRole('heading', { name: 'Log PostgreSQL' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'lock.deadlock: 1 riga' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Righe del log' })).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'Messaggio' })).toBeInTheDocument()
  })
})
