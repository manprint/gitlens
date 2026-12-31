import { act, fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { qk } from '@/api/keys'
import { REFRESH } from '@/api/policy'
import type { Alert } from '@/lib/alerts'
import type { ClusterEvent } from '@/lib/events'
import { CLUSTER } from '@/test/fixture-helpers'
import { NOW } from '@/test/time'
import { ok, sequence, status } from '@/test/msw/handlers'
import { server } from '@/test/msw/server'
import { renderWithProviders } from '@/test/render'

import { EventsPage } from './EventsPage'

const baseAlert: Alert = {
  alert_key: 'alert-1',
  cluster_id: '1',
  datname: 'postgres',
  instance_id: '00000000-0000-4000-8000-000000000001',
  labels: {},
  last_eval_at: '2026-09-01T04:00:00Z',
  resolved_at: null,
  rule_id: 'replication_lag',
  severity: 'warning',
  started_at: '2026-09-01T03:00:00Z',
  state: 'resolved',
  summary: 'Replication lag',
  suppressed: false,
  value: 1,
}

const baseEvent: ClusterEvent = {
  cluster_id: '1',
  event_id: 1,
  instance_id: null,
  payload: {},
  ts: '2026-09-01T04:00:00Z',
  type: 'agent_up',
}

function alert(overrides: Partial<Alert> = {}): Alert {
  return { ...baseAlert, ...overrides }
}

function event(overrides: Partial<ClusterEvent> = {}): ClusterEvent {
  return { ...baseEvent, ...overrides }
}

async function settle() {
  await act(async () => {
    for (let attempt = 0; attempt < 10; attempt += 1) {
      await vi.advanceTimersByTimeAsync(0)
      await Promise.resolve()
    }
  })
}

async function renderPage(
  route = '/events?range=1h',
  events: ClusterEvent[] = [baseEvent],
  alerts: Alert[] = [baseAlert],
) {
  server.use(ok('getEvents', events), ok('getAlerts', alerts), ok('getSilences', []))
  const view = renderWithProviders(<EventsPage />, { route })
  await settle()
  return view
}

/** The Suppression cell of the first alert row; the Alert column is the row header. */
function suppressionCell() {
  const table = screen.getByRole('table', { name: 'Alert suppression status' })
  const headers = within(table)
    .getAllByRole('columnheader')
    .map((header) => header.textContent)
  const row = within(table).getAllByRole('row')[1]!
  return within(row).getAllByRole('cell')[headers.indexOf('Suppression') - 1]
}

describe('EventsPage', () => {
  it('UI-ALERT-050 renders a positive no-firing state with the end of the last alert', async () => {
    // Not an evaluation time: an ended alert is evaluated no more, so the newest one
    // read as an engine that stopped back then.
    await renderPage(
      '/events?range=1h',
      [baseEvent],
      [
        alert({ alert_key: 'old', state: 'resolved', resolved_at: '2026-09-01T02:00:00Z' }),
        alert({ alert_key: 'new', state: 'resolved', resolved_at: '2026-09-01T03:30:00Z' }),
      ],
    )

    expect(
      screen.getByText('No alerts firing. Last resolved: 2026-09-01 03:30:00 UTC.'),
    ).toBeInTheDocument()
  })

  it('UI-ALERT-050b says only that nothing fires when no alert ever ended', async () => {
    await renderPage('/events?range=1h', [baseEvent], [])

    expect(screen.getByText('No alerts firing.')).toBeInTheDocument()
  })

  it('UI-ALERT-051 states that the event list is capped at the server maximum', async () => {
    const events = Array.from({ length: 1_000 }, (_, index) =>
      event({
        event_id: index + 1,
        ts: `2026-09-01T04:${String(index % 60).padStart(2, '0')}:00Z`,
      }),
    )
    await renderPage('/events?limit=1000&range=1h', events)

    expect(screen.getByRole('note')).toHaveTextContent(/capped at 1,000 results/i)
  })

  it('UI-ALERT-052 renders suppression as Unknown when silences fail', async () => {
    server.use(
      ok('getEvents', [baseEvent]),
      ok('getAlerts', [alert()]),
      status('getSilences', 500, { error: 'internal_error', detail: 'silences unavailable' }),
    )
    // The per-alert suppression is the Alert status tab of the page (15.3).
    renderWithProviders(<EventsPage />, { route: '/events?range=1h&section=alerts' })
    await settle()

    expect(suppressionCell()).toHaveTextContent(/^Unknown$/)
    expect(screen.queryByText(/Not suppressed/i)).not.toBeInTheDocument()
  })

  it('UI-ALERT-053 marks an old event snapshot as Stale', async () => {
    const view = await renderPage()
    view.queryClient.setQueryData(
      qk.events(undefined, undefined, { durationMs: 60 * 60 * 1_000 }, 100),
      [baseEvent],
      { updatedAt: Date.now() - REFRESH.activity.staleAfter },
    )
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000)
    })

    expect(screen.getByRole('status', { name: /Stale data:/i })).toBeInTheDocument()
  })

  it('UI-ALERT-054 navigates a 401 to login exactly once', async () => {
    server.use(status('getEvents', 401), ok('getAlerts', [baseAlert]), ok('getSilences', []))
    const view = renderWithProviders(<EventsPage />, { route: '/events?range=1h' })
    await settle()

    expect(view.router.state.location.pathname).toBe('/login')
    expect(view.router.state.location.search).toBe('?next=%2Fevents%3Frange%3D1h')
    await act(async () => {
      await vi.advanceTimersByTimeAsync(REFRESH.alerts.interval * 2)
    })
    expect(view.router.state.location.pathname).toBe('/login')
    expect(view.router.state.location.search).toBe('?next=%2Fevents%3Frange%3D1h')
  })

  it('UI-ALERT-055 retries a server error and renders the recovered timeline', async () => {
    server.use(
      sequence(
        'getEvents',
        { status: 500, body: { error: 'internal_error', detail: 'events unavailable' } },
        [baseEvent],
      ),
      ok('getAlerts', [baseAlert]),
      ok('getSilences', []),
    )
    renderWithProviders(<EventsPage />, { route: '/events?range=1h' })
    await settle()

    expect(screen.getByRole('alert')).toHaveTextContent('Could not load events')
    fireEvent.click(screen.getByRole('button', { name: 'Retry events' }))
    await settle()

    expect(screen.getByRole('heading', { name: 'Event timeline' })).toBeInTheDocument()
  })

  it('UI-ALERT-056 polls alerts at the alerts interval', async () => {
    server.use(
      ok('getEvents', [baseEvent]),
      sequence('getAlerts', [baseAlert], [alert({ state: 'firing', resolved_at: null })]),
      ok('getSilences', []),
    )
    renderWithProviders(<EventsPage />, { route: '/events?range=1h' })
    await settle()

    expect(screen.getByText(/No alerts firing/)).toBeInTheDocument()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(REFRESH.alerts.interval + 1)
    })
    await settle()

    expect(screen.getByText('Firing alerts: 1')).toBeInTheDocument()
  })

  it('UI-ALERT-057 moves a relative window with the clock on each poll', async () => {
    const eventWindows: { from: string | null; to: string | null }[] = []
    server.events.on('request:start', ({ request }) => {
      const url = new URL(request.url)
      if (url.pathname.endsWith('/api/v1/events')) {
        eventWindows.push({ from: url.searchParams.get('from'), to: url.searchParams.get('to') })
      }
    })
    try {
      await renderPage('/events?range=15m')
      vi.setSystemTime(new Date(NOW.getTime() + 10 * 60 * 1_000))
      await act(async () => {
        await vi.advanceTimersByTimeAsync(REFRESH.activity.interval + 1)
      })
      await settle()

      const first = eventWindows[0]
      const latest = eventWindows.at(-1)
      expect(eventWindows.length).toBeGreaterThanOrEqual(2)
      expect(latest?.to).not.toBe(first?.to)
      expect(latest?.from).not.toBe(first?.from)
      expect(new Date(latest?.to ?? 0).getTime()).toBeGreaterThanOrEqual(
        NOW.getTime() + 10 * 60 * 1_000,
      )
    } finally {
      server.events.removeAllListeners()
    }
  })

  it('UI-ALERT-058 counts a suppressed firing alert as suppressed, not firing, as the alerts page does', async () => {
    // The per-alert suppression is the Alert status tab of the page (15.3).
    await renderPage(
      '/events?range=1h&section=alerts',
      [baseEvent],
      [alert({ state: 'firing', suppressed: true })],
    )

    expect(screen.queryByText('Firing alerts: 1')).not.toBeInTheDocument()
    expect(screen.getByText(/No alerts firing/)).toBeInTheDocument()
    expect(suppressionCell()).toHaveTextContent(/^Suppressed$/)
  })
})

describe('EventsPage Full HD layout (D26)', () => {
  it('FHD-APPLY-024 shows the event list on the default tab with the firing status beside the tabs', async () => {
    const view = await renderPage()

    const tabs = screen.getByRole('tablist', { name: 'Event sections' })
    expect(screen.getByRole('tab', { name: 'Events' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getAllByRole('table')).toHaveLength(1)
    expect(screen.getByRole('table', { name: 'Fleet events' })).toBeInTheDocument()
    expect(
      screen.queryByRole('table', { name: 'Alert suppression status' }),
    ).not.toBeInTheDocument()
    expect(screen.getByTestId('events-tab-row')).toContainElement(tabs)
    expect(screen.getByTestId('events-tab-row')).toContainElement(
      screen.getByText(/No alerts firing/),
    )
    expect(view.router.state.location.search).toBe('?range=1h')
  })

  it('FHD-APPLY-025 keeps the alert status tab in ?section= and falls back on an unknown value', async () => {
    const view = await renderPage('/events?range=1h&section=alerts')

    expect(screen.getByRole('tab', { name: 'Alert status' })).toHaveAttribute(
      'aria-selected',
      'true',
    )
    expect(screen.getAllByRole('table')).toHaveLength(1)
    expect(screen.getByRole('table', { name: 'Alert suppression status' })).toBeInTheDocument()
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Events' }))
    await settle()
    expect(view.router.state.location.search).toBe('?range=1h')
    expect(screen.getByRole('table', { name: 'Fleet events' })).toBeInTheDocument()

    view.unmount()
    await renderPage('/events?range=1h&section=unknown')
    expect(screen.getByRole('tab', { name: 'Events' })).toHaveAttribute('aria-selected', 'true')
  })

  it('FHD-APPLY-026 puts the filters in the list header and lists 20 one-line events per page', async () => {
    const failover = event({
      event_id: 99,
      type: 'failover_detected',
      ts: '2026-09-01T05:00:00Z',
      payload: { old_primary: 'old-id', new_primary: 'new-id' },
    })
    const events = [
      failover,
      ...Array.from({ length: 24 }, (_, index) => event({ event_id: index + 1 })),
    ]
    const view = await renderPage('/events?range=1h', events)

    const list = screen.getByRole('region', { name: 'Event timeline' })
    const table = screen.getByRole('table', { name: 'Fleet events' })
    for (const label of ['Cluster', 'Event type', 'Event limit']) {
      const control = within(list).getByLabelText(label)
      expect(control).toHaveClass('min-[1600px]:h-8')
      expect(control.compareDocumentPosition(table) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    }
    expect(table).toHaveClass('min-[1600px]:table-fixed')
    expect(within(table).getAllByRole('row')).toHaveLength(21)
    expect(screen.getByRole('navigation', { name: 'Fleet events pagination' })).toBeInTheDocument()
    // Newest first; the details are cut to one line with the full text in the title.
    const first = within(table).getAllByRole('row')[1]!
    expect(first).toHaveTextContent('failover_detected')
    expect(within(first).getByTitle(/^Old primary: old-id; New primary: new-id\. /)).toHaveClass(
      'min-[1600px]:truncate',
    )
    expect(within(first).getByRole('link', { name: 'new-id' })).toHaveAttribute(
      'href',
      '/instances/new-id',
    )

    fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
    expect(new URLSearchParams(view.router.state.location.search).get('events.page')).toBe('2')
    fireEvent.change(within(list).getByLabelText('Event type'), {
      target: { value: 'failover_detected' },
    })
    await settle()
    const search = new URLSearchParams(view.router.state.location.search)
    expect(search.get('type')).toBe('failover_detected')
    // A narrower list starts on its first page (D23).
    expect(search.get('events.page')).toBeNull()
  })

  it('CLNAME-UI-012 the event list names clusters and instances from the cached cluster list', async () => {
    const view = await renderPage('/events?range=1h', [
      event({ cluster_id: CLUSTER.cluster_id, instance_id: CLUSTER.instances[0].instance_id }),
    ])
    await act(async () => {
      view.queryClient.setQueryData(qk.clusters(), [
        {
          ...CLUSTER,
          name: 'odoo-prod',
          instances: [{ ...CLUSTER.instances[0], display_name: 'odoo-db-1' }],
        },
      ])
      await vi.advanceTimersByTimeAsync(1)
    })

    expect(screen.getByRole('link', { name: 'odoo-prod' })).toHaveAttribute(
      'href',
      `/clusters/${CLUSTER.cluster_id}`,
    )
    expect(screen.getByRole('link', { name: 'odoo-db-1' })).toHaveAttribute(
      'href',
      `/instances/${CLUSTER.instances[0].instance_id}`,
    )
  })
})
