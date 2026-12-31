import { act, fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw/http'
import { delay } from 'msw/utils/delay'
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { REFRESH } from './policy'
import {
  useAdvisorRules,
  useAlert,
  useAlertRules,
  useAlerts,
  useAsh,
  useAshTop,
  useClusterReplication,
  useClusterSettingsDrift,
  useClusterSlots,
  useClusters,
  useClusterTopology,
  useCommand,
  useCoverage,
  useEvents,
  useFinding,
  useFindings,
  useHealthz,
  useInstance,
  useInstanceActivity,
  useInstanceBloat,
  useInstanceCommandAudit,
  useInstanceDatabases,
  useInstanceHost,
  useInstanceIndexes,
  useInstanceSearch,
  useInstanceSettings,
  useInstanceTables,
  useInstances,
  useLocks,
  useMetrics,
  usePlans,
  useQueryMetrics,
  useQueryMetricsList,
  useReadyz,
  useSession,
  useSilences,
  useStatements,
  useWorkloadSeries,
} from './queries'
import { renderWithProviders } from '@/test/render'
import { base as clusters, empty as emptyClusters } from '@/test/fixtures/getClusters'
import { base as topology } from '@/test/fixtures/getClusterTopology'
import { base as searchResults } from '@/test/fixtures/searchInstance'
import { flushNetwork } from '@/test/network'
import { NOW } from '@/test/time'
import { server } from '@/test/msw/server'
import { ok, sequence, status } from '@/test/msw/handlers'

function ClustersProbe() {
  const query = useClusters()
  return (
    <output data-testid="clusters-probe">
      {query.data?.length ?? query.error?.kind ?? 'loading'}
    </output>
  )
}

function TopologyProbe({ id }: { id: string }) {
  const query = useClusterTopology(id)
  return (
    <output data-testid="topology-probe">
      {query.data?.cluster_id ?? query.error?.kind ?? 'loading'}
    </output>
  )
}

function TopologySwitcher() {
  const [id, setId] = useState('cluster-a')
  return (
    <>
      <TopologyProbe id={id} />
      <button type="button" onClick={() => setId('cluster-b')}>
        switch cluster
      </button>
    </>
  )
}

function AgeProbe() {
  const query = useClusters()
  const [, setTick] = useState(0)
  return (
    <>
      <output data-testid="age-probe">{query.dataAge}</output>
      <button type="button" onClick={() => setTick((tick) => tick + 1)}>
        tick clock
      </button>
    </>
  )
}

function setVisibility(state: DocumentVisibilityState) {
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    value: state,
  })
  document.dispatchEvent(new Event('visibilitychange'))
}

async function settleInitialQuery() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0)
  })
}

async function flushQueryNotification() {
  await act(async () => {
    await vi.runOnlyPendingTimersAsync()
  })
}

describe('refresh policies', () => {
  it('keeps staleAfter at least three intervals for every polling surface', () => {
    for (const policy of Object.values(REFRESH)) {
      if (policy.interval > 0 && policy.staleAfter > 0) {
        expect(policy.staleAfter).toBeGreaterThanOrEqual(policy.interval * 3)
      }
    }
  })
})

const RELATIVE_HOUR = { durationMs: 60 * 60 * 1_000 }

function AshWindowProbe() {
  useAsh({ instance_id: 'instance-a' }, RELATIVE_HOUR)
  return null
}

function AshTopWindowProbe() {
  useAshTop({ instance_id: 'instance-a' }, RELATIVE_HOUR)
  return null
}

function ReplicationWindowProbe() {
  useClusterReplication('cluster-a', RELATIVE_HOUR)
  return null
}

function WorkloadWindowProbe() {
  useWorkloadSeries(
    'instance-a',
    { source: 'statements', series: 'calls,hit_ratio', step: '2m', database: 'app' },
    RELATIVE_HOUR,
  )
  return null
}

function MetricWindowProbe() {
  useQueryMetrics({ metric: 'cpu_usage', instance_id: 'instance-a', step: '1m' }, RELATIVE_HOUR)
  return null
}

describe('relative windows', () => {
  afterEach(() => {
    server.events.removeAllListeners()
  })

  // A window read from the render clock gave every completed request a new key,
  // so each poll also started a second request for the next window.
  it.each([
    {
      interval: REFRESH.ash.interval,
      name: 'ASH',
      path: '/api/v1/ash',
      Probe: AshWindowProbe,
    },
    {
      interval: REFRESH.ash.interval,
      name: 'ASH top list',
      path: '/api/v1/ash/top',
      Probe: AshTopWindowProbe,
    },
    {
      interval: REFRESH.cluster.interval,
      name: 'cluster replication',
      path: '/api/v1/clusters/cluster-a/replication',
      Probe: ReplicationWindowProbe,
    },
    {
      interval: REFRESH.activity.interval,
      name: 'overview metric',
      path: '/api/v1/metrics/query',
      Probe: MetricWindowProbe,
    },
    {
      interval: REFRESH.statements.interval,
      name: 'workload series',
      path: '/api/v1/instances/instance-a/workload/series',
      Probe: WorkloadWindowProbe,
    },
  ])(
    'UI-API-016 polls the $name window once per interval, sending the window at each request',
    async ({ interval, path, Probe }) => {
      const requested: URL[] = []
      server.events.on('request:start', ({ request }) => {
        const url = new URL(request.url)
        if (url.pathname.endsWith(path)) requested.push(url)
      })
      server.use(
        ok('getAsh', { buckets: [], enabled: true, resolution_seconds: 30, statistical: false }),
        ok('getAshTop', { entries: [], resolution_seconds: 30, statistical: false }),
        ok('getClusterReplication', { cluster_id: '1', edges: [], step_seconds: 0 }),
        ok('queryMetrics', { series: [] }),
        ok('getWorkloadSeries', { step_seconds: 120, source: 'statements', series: [] }),
      )
      renderWithProviders(<Probe />)
      await flushNetwork()

      const polls = 3
      for (let poll = 0; poll < polls; poll += 1) {
        await act(async () => {
          await vi.advanceTimersByTimeAsync(interval)
        })
        await flushNetwork()
      }

      // The mount fetch, then one per poll: no second request rides along.
      expect(requested).toHaveLength(polls + 1)
      const lastTo = Date.parse(requested.at(-1)?.searchParams.get('to') ?? '')
      expect(Math.abs(lastTo - (NOW.getTime() + polls * interval))).toBeLessThan(1_000)
    },
  )

  it('WSER-UI-001 sends the workload source, series, step and database', async () => {
    const requested: URL[] = []
    server.events.on('request:start', ({ request }) => {
      requested.push(new URL(request.url))
    })
    server.use(ok('getWorkloadSeries', { step_seconds: 120, source: 'statements', series: [] }))
    renderWithProviders(<WorkloadWindowProbe />)
    await flushNetwork()

    const url = requested.find(({ pathname }) => pathname.endsWith('/workload/series'))
    expect(url?.pathname).toBe('/api/v1/instances/instance-a/workload/series')
    expect(Object.fromEntries(url?.searchParams ?? [])).toMatchObject({
      database: 'app',
      series: 'calls,hit_ratio',
      source: 'statements',
      step: '2m',
    })
    expect(url?.searchParams.get('from')).not.toBeNull()
  })
})

function SearchReadsProbe() {
  const [term, setTerm] = useState(' o ')
  useStatements({ instance_id: 'instance-a', limit: 200, q: term }, { durationMs: 60 * 60 * 1_000 })
  useFindings({ state: 'all', q: term })
  useInstanceSearch('instance-a', { q: term, kinds: 'indexes,tables' })
  return (
    <button type="button" onClick={() => setTerm('  orders ')}>
      search orders
    </button>
  )
}

describe('full search reads', () => {
  afterEach(() => {
    server.events.removeAllListeners()
  })

  // D20: the term goes to the server, which filters before its limit; a term
  // the server would refuse asks nothing of the search endpoint.
  it('sends q to statements, findings and the instance search, and waits for 2 characters', async () => {
    const requested: URL[] = []
    server.events.on('request:start', ({ request }) => {
      requested.push(new URL(request.url))
    })
    server.use(
      ok('getStatements', { statements: [], truncated: false, comparable_scope: 'cluster' }),
      ok('getFindings', []),
      ok('searchInstance', searchResults),
    )
    renderWithProviders(<SearchReadsProbe />)
    await flushNetwork()
    // ' o ' is one character once trimmed: no search, and no q on the reads.
    expect(requested.filter(({ pathname }) => pathname.endsWith('/search'))).toHaveLength(0)
    for (const suffix of ['/statements', '/findings']) {
      const url = requested.find(({ pathname }) => pathname.endsWith(suffix))
      expect(url?.searchParams.has('q')).toBe(false)
    }

    fireEvent.click(screen.getByRole('button', { name: 'search orders' }))
    await flushNetwork()
    const find = (suffix: string) =>
      requested.filter(({ pathname }) => pathname.endsWith(suffix)).at(-1)?.searchParams
    expect(find('/statements')?.get('q')).toBe('orders')
    expect(find('/findings')?.get('q')).toBe('orders')
    expect(find('/instances/instance-a/search')?.get('q')).toBe('orders')
    expect(find('/instances/instance-a/search')?.get('kinds')).toBe('indexes,tables')
  })
})

describe('query hooks', () => {
  it('UI-API-010 polls at its policy interval', async () => {
    server.use(sequence('getClusters', clusters, emptyClusters))
    renderWithProviders(<ClustersProbe />)
    await settleInitialQuery()

    expect(screen.getByTestId('clusters-probe')).toHaveTextContent('1')
    await act(async () => {
      await vi.advanceTimersByTimeAsync(REFRESH.fleet.interval)
    })
    await flushQueryNotification()
    expect(screen.getByTestId('clusters-probe')).toHaveTextContent('0')
  })

  it('UI-API-011 stops polling while hidden and refetches on return', async () => {
    server.use(sequence('getClusters', clusters, emptyClusters))
    setVisibility('hidden')
    const view = renderWithProviders(<ClustersProbe />)
    await settleInitialQuery()

    expect(screen.getByTestId('clusters-probe')).toHaveTextContent('1')
    await act(async () => {
      await vi.advanceTimersByTimeAsync(REFRESH.fleet.interval)
    })
    expect(screen.getByTestId('clusters-probe')).toHaveTextContent('1')

    await act(async () => {
      setVisibility('visible')
      await vi.advanceTimersByTimeAsync(0)
    })
    await flushQueryNotification()
    expect(screen.getByTestId('clusters-probe')).toHaveTextContent('0')
    view.unmount()
    setVisibility('visible')
  })

  it('UI-API-012 does not retry a 500', async () => {
    server.use(
      sequence(
        'getClusters',
        { status: 500, body: { error: 'internal_error', detail: 'database unavailable' } },
        clusters,
      ),
    )
    renderWithProviders(<ClustersProbe />)
    await settleInitialQuery()

    expect(screen.getByTestId('clusters-probe')).toHaveTextContent('server')
  })

  it('UI-API-013 retries a network error twice then surfaces it', async () => {
    let attempts = 0
    server.use(
      http.get('*/api/v1/clusters', () => {
        attempts += 1
        return HttpResponse.error()
      }),
    )
    renderWithProviders(<ClustersProbe />)
    await settleInitialQuery()
    await flushQueryNotification()

    expect(screen.getByTestId('clusters-probe')).toHaveTextContent('network')
    expect(attempts).toBe(3)
  })

  it('UI-API-014 does not keep identity-scoped data under a new cluster id', async () => {
    let calls = 0
    server.use(
      http.get('*/api/v1/clusters/:id/topology', async () => {
        calls += 1
        if (calls > 1) {
          await delay(100)
        }
        return HttpResponse.json({
          ...topology,
          cluster_id: calls === 1 ? 'cluster-a' : 'cluster-b',
        })
      }),
    )
    renderWithProviders(<TopologySwitcher />)
    await settleInitialQuery()

    expect(screen.getByTestId('topology-probe')).toHaveTextContent('cluster-a')
    fireEvent.click(screen.getByRole('button', { name: 'switch cluster' }))
    expect(screen.getByTestId('topology-probe')).not.toHaveTextContent('cluster-a')

    await act(async () => {
      await vi.advanceTimersByTimeAsync(100)
    })
    await flushQueryNotification()
    expect(screen.getByTestId('topology-probe')).toHaveTextContent('cluster-b')
  })

  it('UI-API-015 derives dataAge from the query client timestamp', async () => {
    server.use(sequence('getClusters', clusters))
    renderWithProviders(<AgeProbe />)
    await settleInitialQuery()

    expect(screen.getByTestId('age-probe')).toHaveTextContent('0')
    await act(async () => {
      vi.advanceTimersByTime(1_234)
      await Promise.resolve()
    })
    fireEvent.click(screen.getByRole('button', { name: 'tick clock' }))
    expect(screen.getByTestId('age-probe')).toHaveTextContent('1234')
  })

  it('exercises every exported GET hook through the typed client', async () => {
    const operations = [
      'getClusters',
      'getClusterTopology',
      'getClusterReplication',
      'getClusterSettingsDrift',
      'getClusterSlots',
      'getInstances',
      'getInstance',
      'getInstanceActivity',
      'getInstanceDatabases',
      'getInstanceHost',
      'getInstanceSettings',
      'getInstanceTables',
      'getInstanceIndexes',
      'getInstanceBloat',
      'getInstanceCommandAudit',
      'getCoverage',
      'searchInstance',
      'getLocks',
      'queryMetrics',
      'getEvents',
      'getStatements',
      'getAsh',
      'getAshTop',
      'getPlans',
      'getAlerts',
      'getAlert',
      'getAlertRules',
      'getSilences',
      'getFindings',
      'getFinding',
      'getAdvisorRules',
      'getCommand',
      'getSession',
      'healthz',
      'readyz',
      'getMetrics',
    ] as const
    server.use(...operations.map((operation) => status(operation, 500)))

    renderWithProviders(
      <>
        <HookProbe label="clusters" useHook={useClustersForCoverage} />
        <HookProbe label="cluster-topology" useHook={useClusterTopologyForCoverage} />
        <HookProbe label="cluster-replication" useHook={useClusterReplicationForCoverage} />
        <HookProbe label="cluster-drift" useHook={useClusterSettingsDriftForCoverage} />
        <HookProbe label="cluster-slots" useHook={useClusterSlotsForCoverage} />
        <HookProbe label="instances" useHook={useInstancesForCoverage} />
        <HookProbe label="instance" useHook={useInstanceForCoverage} />
        <HookProbe label="instance-activity" useHook={useInstanceActivityForCoverage} />
        <HookProbe label="instance-databases" useHook={useInstanceDatabasesForCoverage} />
        <HookProbe label="instance-host" useHook={useInstanceHostForCoverage} />
        <HookProbe label="instance-settings" useHook={useInstanceSettingsForCoverage} />
        <HookProbe label="instance-tables" useHook={useInstanceTablesForCoverage} />
        <HookProbe label="instance-indexes" useHook={useInstanceIndexesForCoverage} />
        <HookProbe label="instance-bloat" useHook={useInstanceBloatForCoverage} />
        <HookProbe label="instance-command-audit" useHook={useInstanceCommandAuditForCoverage} />
        <HookProbe label="coverage" useHook={useCoverageForCoverage} />
        <HookProbe label="instance-search" useHook={useInstanceSearchForCoverage} />
        <HookProbe label="locks" useHook={useLocksForCoverage} />
        <HookProbe label="query-metrics" useHook={useQueryMetricsForCoverage} />
        <HookProbe label="events" useHook={useEventsForCoverage} />
        <HookProbe label="statements" useHook={useStatementsForCoverage} />
        <HookProbe label="ash" useHook={useAshForCoverage} />
        <HookProbe label="ash-top" useHook={useAshTopForCoverage} />
        <HookProbe label="plans" useHook={usePlansForCoverage} />
        <HookProbe label="alerts" useHook={useAlertsForCoverage} />
        <HookProbe label="alert" useHook={useAlertForCoverage} />
        <HookProbe label="alert-rules" useHook={useAlertRulesForCoverage} />
        <HookProbe label="silences" useHook={useSilencesForCoverage} />
        <HookProbe label="findings" useHook={useFindingsForCoverage} />
        <HookProbe label="finding" useHook={useFindingForCoverage} />
        <HookProbe label="advisor-rules" useHook={useAdvisorRulesForCoverage} />
        <HookProbe label="command" useHook={useCommandForCoverage} />
        <HookProbe label="session" useHook={useSessionForCoverage} />
        <HookProbe label="healthz" useHook={useHealthzForCoverage} />
        <HookProbe label="readyz" useHook={useReadyzForCoverage} />
        <HookProbe label="metrics" useHook={useMetricsForCoverage} />
      </>,
    )
    await settleInitialQuery()

    expect(screen.getAllByText('error')).toHaveLength(operations.length)
  })
})

function HookProbe({ label, useHook }: { label: string; useHook: () => { error: unknown } }) {
  const query = useHook()
  return <output data-testid={`hook-${label}`}>{query.error ? 'error' : 'loading'}</output>
}

function useClustersForCoverage() {
  return useClusters()
}

function useClusterTopologyForCoverage() {
  return useClusterTopology('cluster-a')
}

function useClusterReplicationForCoverage() {
  return useClusterReplication('cluster-a', {
    from: '2026-08-27T00:00:00Z',
    to: '2026-08-27T01:00:00Z',
  })
}

function useClusterSettingsDriftForCoverage() {
  return useClusterSettingsDrift('cluster-a')
}

function useClusterSlotsForCoverage() {
  return useClusterSlots('cluster-a')
}

function useInstancesForCoverage() {
  return useInstances()
}

function useInstanceForCoverage() {
  return useInstance('instance-a')
}

function useInstanceActivityForCoverage() {
  return useInstanceActivity('instance-a')
}

function useInstanceDatabasesForCoverage() {
  return useInstanceDatabases('instance-a')
}

function useInstanceHostForCoverage() {
  return useInstanceHost('instance-a')
}

function useInstanceSettingsForCoverage() {
  return useInstanceSettings('instance-a', { changed_since: '2026-08-27T00:00:00Z' })
}

function useInstanceTablesForCoverage() {
  return useInstanceTables('instance-a')
}

function useInstanceIndexesForCoverage() {
  return useInstanceIndexes('instance-a')
}

function useInstanceBloatForCoverage() {
  return useInstanceBloat('instance-a')
}

function useInstanceCommandAuditForCoverage() {
  return useInstanceCommandAudit('instance-a')
}

function useCoverageForCoverage() {
  return useCoverage('instance-a')
}

function useInstanceSearchForCoverage() {
  return useInstanceSearch('instance-a', { q: 'orders' })
}

function useLocksForCoverage() {
  return useLocks('instance-a')
}

function useQueryMetricsForCoverage() {
  return useQueryMetrics(
    {
      metric: 'cpu_usage',
      instance_id: 'instance-a',
      step: '1m',
    },
    { from: '2026-08-27T00:00:00Z', to: '2026-08-27T01:00:00Z' },
  )
}

function useEventsForCoverage() {
  return useEvents({}, { durationMs: 60 * 60 * 1_000 })
}

function useStatementsForCoverage() {
  return useStatements({ instance_id: 'instance-a' }, { durationMs: 60 * 60 * 1_000 })
}

function useAshForCoverage() {
  return useAsh({ instance_id: 'instance-a' }, { durationMs: 60 * 60 * 1_000 })
}

function useAshTopForCoverage() {
  return useAshTop({ instance_id: 'instance-a' }, { durationMs: 60 * 60 * 1_000 })
}

function usePlansForCoverage() {
  return usePlans({ queryid: 42 })
}

function useAlertsForCoverage() {
  return useAlerts()
}

function useAlertForCoverage() {
  return useAlert('alert-a')
}

function useAlertRulesForCoverage() {
  return useAlertRules()
}

function useSilencesForCoverage() {
  return useSilences()
}

function useFindingsForCoverage() {
  return useFindings()
}

function useFindingForCoverage() {
  return useFinding('finding-a')
}

function useAdvisorRulesForCoverage() {
  return useAdvisorRules()
}

function useCommandForCoverage() {
  return useCommand('command-a')
}

function useSessionForCoverage() {
  return useSession()
}

function useHealthzForCoverage() {
  return useHealthz()
}

function useReadyzForCoverage() {
  return useReadyz()
}

function useMetricsForCoverage() {
  return useMetrics()
}

function MetricListProbe() {
  const single = useQueryMetrics(
    { metric: 'pg_blks_hit_total', instance_id: 'instance-a', step: '1m' },
    RELATIVE_HOUR,
  )
  const list = useQueryMetricsList(
    [
      { metric: 'pg_blks_hit_total', instance_id: 'instance-a', step: '1m' },
      { metric: 'pg_blks_read_total', instance_id: 'instance-a', step: '1m' },
    ],
    RELATIVE_HOUR,
  )
  return (
    <div data-testid="metric-list-probe">
      {[single, ...list].map((query) => query.data?.series[0]?.value ?? 'none').join(',')}
    </div>
  )
}

describe('useQueryMetricsList', () => {
  afterEach(() => {
    server.events.removeAllListeners()
    setVisibility('visible')
  })

  function countMetricRequests() {
    const metrics: string[] = []
    server.use(
      http.get('*/api/v1/metrics/query', ({ request }) => {
        const metric = new URL(request.url).searchParams.get('metric') ?? ''
        metrics.push(metric)
        return HttpResponse.json({
          series: [{ ts: '2026-08-27T01:00:00Z', value: metric === 'pg_blks_hit_total' ? 3 : 1 }],
        })
      }),
    )
    return metrics
  }

  it('OVC-LIST-001 shares the cache of useQueryMetrics and keeps the list order', async () => {
    const metrics = countMetricRequests()
    renderWithProviders(<MetricListProbe />)
    await flushNetwork()

    expect(screen.getByTestId('metric-list-probe')).toHaveTextContent('3,3,1')
    expect(metrics.filter((metric) => metric === 'pg_blks_hit_total')).toHaveLength(1)
    expect(metrics.filter((metric) => metric === 'pg_blks_read_total')).toHaveLength(1)
  })

  it('OVC-LIST-002 polls at the activity interval, stops while hidden and refetches on return', async () => {
    const metrics = countMetricRequests()
    const view = renderWithProviders(<MetricListProbe />)
    await flushNetwork()
    const reads = () => metrics.filter((metric) => metric === 'pg_blks_read_total').length
    expect(reads()).toBe(1)

    await act(async () => {
      await vi.advanceTimersByTimeAsync(REFRESH.activity.interval)
    })
    await flushNetwork()
    expect(reads()).toBe(2)

    setVisibility('hidden')
    await settleInitialQuery()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(REFRESH.activity.interval * 2)
    })
    expect(reads()).toBe(2)

    await act(async () => {
      setVisibility('visible')
      await vi.advanceTimersByTimeAsync(0)
    })
    await flushNetwork()
    expect(reads()).toBe(3)
    view.unmount()
  })
})
