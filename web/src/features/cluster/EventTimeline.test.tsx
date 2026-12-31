import { fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { renderWithProviders } from '@/test/render'

import { EventTimeline } from './EventTimeline'

const ids = {
  newPrimary: '22222222-2222-2222-2222-222222222222',
  oldPrimary: '11111111-1111-1111-1111-111111111111',
}

function rowOf(type: string): HTMLElement {
  const row = screen
    .getAllByRole('row')
    .find((candidate) => within(candidate).queryByText(type, { selector: 'code' }) !== null)
  if (!row) throw new Error(`no row for ${type}`)
  return row
}

describe('EventTimeline', () => {
  it('UI-CLUS-060 pages a long timeline, one row per event, newest first (GAP-9)', () => {
    renderWithProviders(
      <EventTimeline
        events={Array.from({ length: 30 }, (_, index) => ({
          cluster_id: '1',
          event_id: index + 1,
          instance_id: null,
          payload: {},
          ts: new Date(Date.UTC(2026, 7, 31, 10, index)).toISOString(),
          type: 'agent_up',
        }))}
      />,
    )

    const rows = within(screen.getByRole('table', { name: 'Cluster events' })).getAllByRole('row')
    expect(rows).toHaveLength(21)
    expect(rows[1]).toHaveTextContent('2026-08-31 10:29:00')
    expect(screen.queryByRole('article')).not.toBeInTheDocument()
  })

  it('UI-CLUS-062 a cluster without events does not blame a filter', () => {
    const view = renderWithProviders(<EventTimeline events={[]} />)
    expect(screen.getByRole('status')).toHaveTextContent('No failover recorded for this cluster.')
    view.unmount()
    renderWithProviders(<EventTimeline events={[]} />, { route: '/?type=failover_detected' })
    expect(screen.getByRole('status')).toHaveTextContent('No events match this filter.')
  })

  it('UI-CLUS-031 failover_detected renders old and new primary as instance links', () => {
    renderWithProviders(
      <EventTimeline
        events={[
          {
            cluster_id: '1',
            event_id: 1,
            instance_id: ids.newPrimary,
            payload: { new_primary: ids.newPrimary, old_primary: ids.oldPrimary },
            ts: '2026-08-31T10:00:00Z',
            type: 'failover_detected',
          },
        ]}
      />,
    )

    expect(screen.getByRole('link', { name: ids.oldPrimary })).toHaveAttribute(
      'href',
      `/instances/${ids.oldPrimary}`,
    )
    expect(screen.getByRole('link', { name: ids.newPrimary })).toHaveAttribute(
      'href',
      `/instances/${ids.newPrimary}`,
    )
  })

  it('UI-CLUS-032 cluster_id_changed is rendered as a critical invariant violation', () => {
    renderWithProviders(
      <EventTimeline
        events={[
          {
            cluster_id: '1',
            event_id: 2,
            instance_id: null,
            payload: {},
            ts: '2026-08-31T10:00:00Z',
            type: 'cluster_id_changed',
          },
        ]}
      />,
    )

    expect(screen.getByRole('alert')).toHaveTextContent('invariant violation I-1')
    expect(screen.getByText('critical')).toHaveAttribute('data-severity', 'critical')
  })

  it('UI-CLUS-033 an unrecognised type renders its raw string rather than being dropped', () => {
    renderWithProviders(
      <EventTimeline
        events={[
          {
            cluster_id: '1',
            event_id: 3,
            instance_id: null,
            payload: {},
            ts: '2026-08-31T10:00:00Z',
            type: 'future_event',
          },
        ]}
      />,
    )

    const row = rowOf('future_event')
    expect(within(row).getByText('Unknown event type')).toBeInTheDocument()
    expect(within(row).getByText('info')).toHaveAttribute('data-severity', 'info')
  })

  it('UI-CLUS-034 the type filter round-trips through the URL', () => {
    const { router } = renderWithProviders(
      <EventTimeline
        events={[
          {
            cluster_id: '1',
            event_id: 4,
            instance_id: null,
            payload: {},
            ts: '2026-08-31T10:00:00Z',
            type: 'agent_up',
          },
          {
            cluster_id: '1',
            event_id: 5,
            instance_id: null,
            payload: {},
            ts: '2026-08-31T09:00:00Z',
            type: 'agent_down',
          },
        ]}
      />,
      { route: '/clusters/1?type=agent_down' },
    )

    expect(screen.getByText('Agent down')).toBeInTheDocument()
    expect(screen.queryByText('Agent recovered')).not.toBeInTheDocument()

    fireEvent.change(screen.getByRole('combobox', { name: 'Filter events by type' }), {
      target: { value: 'agent_up' },
    })
    expect(router.state.location.search).toBe('?type=agent_up')
    expect(screen.getByText('Agent recovered')).toBeInTheDocument()
  })

  it('UI-CLUS-051 says how many counters reset when the event carries the count', () => {
    renderWithProviders(
      <EventTimeline
        events={[
          {
            cluster_id: '1',
            event_id: 4,
            instance_id: null,
            payload: { count: 3, series: [] },
            ts: '2026-08-31T10:00:00Z',
            type: 'counter_reset_detected',
          },
        ]}
      />,
    )

    expect(screen.getByText('3 counters reset.')).toBeInTheDocument()
  })

  it('UI-CLUS-053 names the database of a counter reset, or the instance when it covers all of it', () => {
    renderWithProviders(
      <EventTimeline
        events={[
          {
            cluster_id: '1',
            event_id: 5,
            instance_id: null,
            payload: { count: 2, database: 'app', series: [] },
            ts: '2026-08-31T10:00:00Z',
            type: 'counter_reset_detected',
          },
          {
            cluster_id: '1',
            event_id: 6,
            instance_id: null,
            payload: { count: 1, database: '', series: [] },
            ts: '2026-08-31T09:00:00Z',
            type: 'counter_reset_detected',
          },
        ]}
      />,
    )

    expect(screen.getByText('2 counters reset in database app.')).toBeInTheDocument()
    expect(screen.getByText('1 counter reset on this instance.')).toBeInTheDocument()
  })

  it('UI-CLUS-050 titles the four emitted types the taxonomy lacked instead of the unknown fallback', () => {
    // The literals the server writes to the events table: staleness.go,
    // inventory.go and pipeline.go.
    const emitted = [
      'instance_unreachable',
      'instance_reachable',
      'cardinality_truncated',
      'cluster_identity_conflict',
    ]
    renderWithProviders(
      <EventTimeline
        events={emitted.map((type, index) => ({
          cluster_id: '1',
          event_id: index + 1,
          instance_id: null,
          payload: {},
          ts: '2026-08-31T10:00:00Z',
          type,
        }))}
      />,
    )

    expect(screen.queryByText('Unknown event type')).not.toBeInTheDocument()
    expect(screen.getByText('Instance unreachable')).toBeInTheDocument()
    expect(screen.getByText('Instance reachable')).toBeInTheDocument()
    expect(screen.getByText('Series truncated by cardinality budget')).toBeInTheDocument()
    expect(within(rowOf('cluster_identity_conflict')).getByText('warning')).toHaveAttribute(
      'data-severity',
      'warning',
    )
  })

  it('UI-CLUS-037 an event with a malformed timestamp shows Unknown time, not a blank time', () => {
    renderWithProviders(
      <EventTimeline
        events={[
          {
            cluster_id: '1',
            event_id: 1,
            instance_id: null,
            payload: {},
            ts: 'not-a-date',
            type: 'agent_up',
          },
        ]}
      />,
    )

    expect(screen.getByText('Unknown time')).toBeInTheDocument()
  })
})
