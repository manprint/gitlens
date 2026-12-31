import { act, fireEvent, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { Cluster } from '@/api/types'
import { REFRESH } from '@/api/policy'
import { qk } from '@/api/keys'
import { expectNoA11yViolations } from '@/test/a11y'
import { CLUSTER, CLUSTER_ID, INSTANCE_ID } from '@/test/fixture-helpers'
import { base as topologyBase } from '@/test/fixtures/getClusterTopology'
import { base as replicationBase } from '@/test/fixtures/getClusterReplication'
import { base as slotsBase, inactive as inactiveSlots } from '@/test/fixtures/getClusterSlots'
import { renderWithProviders } from '@/test/render'
import { never, ok, sequence, status } from '@/test/msw/handlers'
import { server } from '@/test/msw/server'

import { ClusterPage } from './ClusterPage'

vi.mock('echarts-for-react/lib/core', () => ({
  default: () => <div data-testid="mock-echarts" />,
}))

vi.mock('./TopologyGraph', () => ({
  TopologyGraph: ({
    instances,
    topology,
    replayLagByInstance,
    onEdgeSelect,
  }: {
    instances: readonly unknown[]
    topology: readonly unknown[]
    replayLagByInstance: ReadonlyMap<string, number | null>
    onEdgeSelect: (edge: { from: string; to: string }) => void
  }) => (
    <section aria-label="Replication topology graph" data-testid="cluster-topology-graph">
      <h2>Replication topology</h2>
      <p>
        {instances.length} instance{instances.length === 1 ? '' : 's'}, {topology.length}{' '}
        replication edge{topology.length === 1 ? '' : 's'}.
      </p>
      <p data-testid="graph-lag">{JSON.stringify([...replayLagByInstance])}</p>
      <button onClick={() => onEdgeSelect({ from: INSTANCE_ID, to: OTHER_ID })}>edge</button>
    </section>
  ),
}))

const OTHER_ID = '00000000-0000-4000-8000-000000000099'
const cluster = CLUSTER as unknown as Cluster

function configurePage() {
  server.use(
    ok('getClusters', [cluster]),
    ok('getClusterTopology', topologyBase),
    ok('getClusterReplication', replicationBase),
    ok('getClusterSettingsDrift', []),
    ok('getClusterSlots', slotsBase),
  )
}

async function settle() {
  await act(async () => {
    for (let attempt = 0; attempt < 10; attempt += 1) {
      await vi.advanceTimersByTimeAsync(0)
      await Promise.resolve()
    }
  })
}

function renderPage(section?: string) {
  return renderWithProviders(<ClusterPage clusterId={CLUSTER_ID} />, {
    route: section ? `/clusters/${CLUSTER_ID}?section=${section}` : `/clusters/${CLUSTER_ID}`,
  })
}

/** Opens a tab of the cluster page (Radix tabs switch on mouse down). */
async function openTab(name: string) {
  fireEvent.mouseDown(screen.getByRole('tab', { name }))
  await settle()
}

afterEach(() => {
  server.events.removeAllListeners()
})

describe('ClusterPage', () => {
  it('CLNAME-UI-007 titles the page with the cluster name, else Cluster and its id', async () => {
    configurePage()
    server.use(ok('getClusters', [{ ...cluster, name: 'odoo-prod' }]))
    const { unmount } = renderPage()
    await settle()
    const heading = screen.getByRole('heading', { level: 1, name: 'odoo-prod' })
    // From 1600 px a long name is cut to one line; the whole name stays in the tooltip.
    expect(heading).toHaveAttribute('title', 'odoo-prod')
    unmount()

    server.use(ok('getClusters', [{ ...cluster, name: null }]))
    renderPage()
    await settle()
    expect(
      screen.getByRole('heading', { level: 1, name: `Cluster ${CLUSTER_ID}` }),
    ).toBeInTheDocument()
  })

  it('UI-CLUS-040 renders not found with a link back for an unknown cluster id', async () => {
    configurePage()
    server.use(status('getClusterTopology', 404))
    renderPage()
    await settle()

    expect(screen.getByRole('heading', { name: 'Cluster not found' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to fleet overview' })).toHaveAttribute(
      'href',
      '/',
    )
  })

  it('UI-CLUS-041 renders one node and explicit no-replication text for a standalone cluster', async () => {
    configurePage()
    renderPage()
    await settle()

    expect(screen.getByTestId('cluster-topology-graph')).toHaveTextContent(
      '1 instance, 0 replication edges',
    )
    expect(screen.getByText('No replication observed for this cluster.')).toBeInTheDocument()
    vi.useRealTimers()
    await expectNoA11yViolations(document.body)
  })

  it('UI-CLUS-048 shows loading, not clean empty states, while lag, slots and drift are pending', async () => {
    server.use(
      ok('getClusters', [cluster]),
      ok('getClusterTopology', topologyBase),
      never('getClusterReplication'),
      never('getClusterSettingsDrift'),
      never('getClusterSlots'),
    )
    renderPage()
    await settle()

    // One tab at a time (15.3): each pending tab shows its own loading text.
    await openTab('Replication lag')
    expect(screen.queryByText('No replication lag data in this range')).not.toBeInTheDocument()
    expect(screen.getByText('Loading replication lag')).toBeInTheDocument()
    await openTab('Replication slots')
    expect(screen.queryByText('No replication slots')).not.toBeInTheDocument()
    expect(screen.getByText('Loading replication slots')).toBeInTheDocument()
    await openTab('Configuration drift')
    expect(screen.queryByText('No drift detected')).not.toBeInTheDocument()
    expect(screen.getByText('Loading configuration drift')).toBeInTheDocument()
  })

  it('UI-CLUS-042 keeps the graph and marks lag charts unavailable after a replication failure', async () => {
    configurePage()
    server.use(
      status('getClusterReplication', 500, { error: 'internal_error', detail: 'lag unavailable' }),
    )
    renderPage()
    await settle()

    expect(screen.getByTestId('cluster-topology-graph')).toBeInTheDocument()
    await openTab('Replication lag')
    expect(screen.getByRole('alert')).toHaveTextContent('Could not load replication lag charts')
    vi.useRealTimers()
    await expectNoA11yViolations(document.body)
  })

  it('UI-CLUS-043 renders Stale in the header when the last snapshot ages past the threshold', async () => {
    configurePage()
    const view = renderPage()
    await settle()

    view.queryClient.setQueryData(qk.clusterTopology(CLUSTER_ID), topologyBase, {
      updatedAt: Date.now() - REFRESH.cluster.staleAfter,
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000)
    })

    expect(screen.getByRole('status', { name: /Stale data:/i })).toBeInTheDocument()
  })

  it('UI-CLUS-044 navigates a 401 to login exactly once', async () => {
    configurePage()
    server.use(status('getClusterTopology', 401))
    const view = renderPage()
    await settle()

    expect(view.router.state.location.pathname).toBe('/login')
    expect(view.router.state.location.search).toBe(`?next=%2Fclusters%2F${CLUSTER_ID}`)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(REFRESH.cluster.interval * 2)
    })
    expect(view.router.state.location.pathname).toBe('/login')
  })

  it('UI-CLUS-045 polls at the cluster interval', async () => {
    configurePage()
    const edge = {
      confidence: 'high' as const,
      from: INSTANCE_ID,
      sync_state: 'sync',
      to: '00000000-0000-4000-8000-000000000002',
      type: 'streaming',
    }
    server.use(sequence('getClusterTopology', topologyBase, { ...topologyBase, topology: [edge] }))
    renderPage()
    await settle()

    expect(screen.getByTestId('cluster-topology-graph')).toHaveTextContent('0 replication edges')
    await act(async () => {
      await vi.advanceTimersByTimeAsync(REFRESH.cluster.interval)
      await vi.runOnlyPendingTimersAsync()
    })
    await settle()
    expect(screen.getByTestId('cluster-topology-graph')).toHaveTextContent('1 replication edge')
  })

  it('UI-CLUS-046 lists the replication slots the slots endpoint reports', async () => {
    configurePage()
    server.use(ok('getClusterSlots', inactiveSlots))
    renderPage('slots')
    await settle()

    const table = screen.getByRole('table', { name: 'Replication slots' })
    expect(table).toHaveTextContent('standby_1')
    expect(table).toHaveTextContent('postgres.example.test:5432')
    expect(table).toHaveTextContent('Inactive')
    expect(table).toHaveTextContent('2.0 GiB')
    expect(table).toHaveTextContent('1h 0m')
  })

  it('gives the graph the replay lag now and opens the lag chart of a selected arc', async () => {
    configurePage()
    server.use(
      ok('getClusterReplication', {
        ...replicationBase,
        edges: [
          {
            from: INSTANCE_ID,
            to: OTHER_ID,
            metric: 'replay_lag_sec',
            series: [{ ts: new Date(Date.now() - 5_000).toISOString(), value: 1.5 }],
          },
        ],
      }),
    )
    renderPage()
    await settle()
    expect(screen.getByTestId('graph-lag')).toHaveTextContent(`[["${INSTANCE_ID}",1.5]]`)

    fireEvent.click(screen.getByRole('button', { name: 'edge' }))
    await settle()
    expect(screen.getByRole('tab', { name: 'Replication lag' })).toHaveAttribute(
      'aria-selected',
      'true',
    )
    expect(screen.getByRole('article')).toHaveAttribute('aria-current', 'true')
  })

  it('UI-CLUS-047 keeps the page when the slots endpoint fails', async () => {
    configurePage()
    server.use(status('getClusterSlots', 500, { error: 'internal_error', detail: 'no slots' }))
    renderPage()
    await settle()

    expect(screen.getByTestId('cluster-topology-graph')).toBeInTheDocument()
    await openTab('Replication slots')
    expect(screen.getByRole('alert')).toHaveTextContent('Could not load replication slots')
  })

  // A relative window read from the render clock gave every poll a second request.
  it('UI-CLUS-049 sends one replication request per poll for a relative range', async () => {
    const replicationRequests: string[] = []
    server.events.on('request:start', ({ request }) => {
      if (new URL(request.url).pathname.endsWith(`/clusters/${CLUSTER_ID}/replication`)) {
        replicationRequests.push(request.url)
      }
    })
    configurePage()
    renderPage()
    await settle()

    const polls = 3
    for (let poll = 0; poll < polls; poll += 1) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(REFRESH.cluster.interval)
      })
      await settle()
    }

    // The mount fetch, then one per poll.
    expect(replicationRequests).toHaveLength(polls + 1)
  })

  it('CLTAB-001 opens Topology by default and CLTAB-004 writes nothing to the URL', async () => {
    configurePage()
    const view = renderPage()
    await settle()

    expect(screen.getByRole('tab', { name: 'Topology' })).toHaveAttribute('aria-selected', 'true')
    expect(view.router.state.location.search).toBe('')
    expect(screen.getByText(/Cluster identity:/)).toBeInTheDocument()
  })

  it('CLTAB-002 ?section=lag selects the lag tab and CLTAB-003 an unknown one falls back', async () => {
    configurePage()
    const view = renderPage('lag')
    await settle()
    expect(screen.getByRole('tab', { name: 'Replication lag' })).toHaveAttribute(
      'aria-selected',
      'true',
    )
    expect(screen.getByText(/Cluster identity:/)).toBeInTheDocument()
    view.unmount()

    configurePage()
    renderPage('nonsense')
    await settle()
    expect(screen.getByRole('tab', { name: 'Topology' })).toHaveAttribute('aria-selected', 'true')
  })

  it('CLTAB-006 mounts only the active tab while the page keeps every query', async () => {
    const requested: string[] = []
    server.events.on('request:start', ({ request }) => {
      requested.push(new URL(request.url).pathname)
    })
    configurePage()
    const view = renderPage('drift')
    await settle()

    expect(screen.queryByTestId('cluster-topology-graph')).toBeNull()
    expect(screen.queryByRole('table', { name: 'Replication slots' })).toBeNull()
    for (const path of ['/topology', '/replication', '/settings-drift', '/slots']) {
      expect(
        requested.some((request) => request.endsWith(path)),
        path,
      ).toBe(true)
    }
    await openTab('Topology')
    expect(screen.getByTestId('cluster-topology-graph')).toBeInTheDocument()
    expect(view.router.state.location.search).toBe('')
  })

  it('CLTAB-007 the cluster tabs have no serious accessibility violations', async () => {
    configurePage()
    renderPage('events')
    await settle()
    vi.useRealTimers()
    await expect(expectNoA11yViolations(document.body)).resolves.toBeUndefined()
  })
})
