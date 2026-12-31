import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw/http'
import { describe, expect, it, vi } from 'vitest'

import type { PermTier, Schemas } from '@/api/types'
import { captionOf } from '@/lib/captions'
import { expectNoA11yViolations } from '@/test/a11y'
import { assertMatchesContract } from '@/test/contract'
import { INSTANCE_ID } from '@/test/fixture-helpers'
import { ok } from '@/test/msw/handlers'
import { server } from '@/test/msw/server'
import { renderWithProviders } from '@/test/render'
import { dataRows, filterTable, searchTable, seq, sortTable } from '@/test/table'

import { RelationsSection } from './RelationsSection'

type RelationResponse = Schemas['RelationResponse']
type RelationItem = RelationResponse['items'][number]
type BloatResponse = Schemas['BloatResponse']

const OBSERVED_AT = '2026-08-28T12:00:00Z'
const COMMAND_ID = '22222222-2222-4222-8222-222222222222'

function item(overrides: Record<string, unknown> = {}): RelationItem {
  return {
    schemaname: 'public',
    relname: 'orders',
    ts: OBSERVED_AT,
    ...overrides,
  }
}

function response(
  items: RelationItem[] = [],
  overrides: Partial<RelationResponse> = {},
): RelationResponse {
  return {
    instance_id: INSTANCE_ID,
    items,
    truncated: false,
    relations_not_reported: null,
    ...overrides,
  }
}

function bloatResponse(
  items: RelationItem[] = [],
  overrides: Partial<BloatResponse> = {},
): BloatResponse {
  return {
    ...response(items),
    skipped_tables: 0,
    skipped_relations: [],
    ...overrides,
  }
}

/**
 * The bloat endpoint serves tables and indexes in one list, and each panel
 * asks for its own object_kind. The mock answers each request with its kind,
 * as the server does; onRequest sees every request.
 */
function bloatByKind(body: BloatResponse, onRequest?: () => void) {
  assertMatchesContract('getInstanceBloat', 200, body)
  return http.get('*/api/v1/instances/:id/bloat', ({ request }) => {
    onRequest?.()
    const kind = new URL(request.url).searchParams.get('object_kind')
    return HttpResponse.json({
      ...body,
      items: body.items.filter((row) => row.object_kind === kind),
    })
  })
}

async function settle() {
  await act(async () => {
    for (let attempt = 0; attempt < 10; attempt += 1) {
      await vi.advanceTimersByTimeAsync(0)
      await Promise.resolve()
    }
  })
}

/** Opens one relation list: the section shows one list at a time (15.3). */
async function openView(name: string) {
  const tab = screen.getByRole('tab', { name })
  fireEvent.mouseDown(tab)
  fireEvent.click(tab)
  await settle()
}

function renderRelations({
  tables = response(),
  indexes = response(),
  bloat = bloatResponse(),
  currentTier = 'T1',
  role,
}: {
  tables?: RelationResponse
  indexes?: RelationResponse
  bloat?: BloatResponse
  currentTier?: PermTier
  role?: string
} = {}) {
  server.use(ok('getInstanceTables', tables), ok('getInstanceIndexes', indexes), bloatByKind(bloat))
  return renderWithProviders(
    <RelationsSection instanceId={INSTANCE_ID} currentTier={currentTier} role={role} />,
    { route: `/instances/${INSTANCE_ID}` },
  )
}

describe('RelationsSection', () => {
  it('HA-V-10-2 a standby says its statistics are its own, a primary does not', async () => {
    const standbyNotes = () =>
      screen
        .queryAllByRole('note')
        .filter((note) => /statistics are this standby's own/i.test(note.textContent ?? ''))
    const { unmount } = renderRelations({ role: 'standby' })
    await settle()
    expect(standbyNotes()).toHaveLength(1)
    unmount()
    renderRelations({ role: 'primary' })
    await settle()
    expect(standbyNotes()).toHaveLength(0)
  })

  it('UI-INST-050 renders the shared truncation budget and configuration key', async () => {
    renderRelations({
      tables: response([item({ n_live_tup: 100, n_dead_tup: 10 })], { truncated: true }),
      indexes: response([item({ indexrelname: 'orders_pkey', idx_scan_rate: 3 })], {
        truncated: true,
      }),
      bloat: bloatResponse(
        [
          item({ object_kind: 'table', bloat_bytes: 2048, method: 'estimate' }),
          item({
            object_kind: 'index',
            indexrelname: 'orders_pkey',
            bloat_bytes: 512,
            method: 'estimate',
          }),
        ],
        { truncated: true },
      ),
    })
    await settle()

    const notice = (noun: string, key: string) =>
      new RegExp(
        `This list is incomplete: the agent reports only the top ${noun} of each database\\. Raise the limit with ${key.replaceAll('.', '\\.')}\\.`,
      )
    expect(screen.getAllByText(notice('tables', 'checks.table_stats.top_n'))).toHaveLength(1)
    await openView('Indexes')
    expect(screen.getAllByText(notice('indexes', 'checks.index_stats.top_n'))).toHaveLength(1)
    await openView('Table bloat')
    expect(screen.getAllByText(notice('tables', 'checks.bloat_estimate.top_n'))).toHaveLength(1)
    await openView('Index bloat')
    expect(screen.getAllByText(notice('indexes', 'checks.bloat_estimate.top_n'))).toHaveLength(1)
  })

  it('UI-INST-051 does not show a truncation notice for complete responses', async () => {
    renderRelations({
      tables: response([item({ n_live_tup: 100 })]),
      indexes: response([item({ indexrelname: 'orders_pkey' })]),
      bloat: bloatResponse([item({ object_kind: 'table', bloat_bytes: 2048, method: 'estimate' })]),
    })
    await settle()

    expect(screen.queryByText(/This list is incomplete/)).not.toBeInTheDocument()
  })

  it('UI-INST-052 states the bloat estimate caveat in the caption, not in a long description', async () => {
    renderRelations({
      bloat: bloatResponse([item({ object_kind: 'table', bloat_bytes: 2048, method: 'estimate' })]),
    })
    await settle()

    await openView('Table bloat')
    // The caveat sits in the caption's ⓘ; the old long description is gone.
    expect(screen.getAllByText(captionOf('relations.table-bloat').what).length).toBeGreaterThan(0)
    expect(screen.queryByText(/statistical estimate, not a measurement/)).not.toBeInTheDocument()
    expect(captionOf('relations.table-bloat').howToRead).toContain('Estimated, not measured')
  })

  it('UI-INST-053 omits never-analysed relations instead of showing zero bloat', async () => {
    renderRelations({
      tables: response([item({ n_live_tup: 100 })]),
      bloat: bloatResponse([]),
    })
    await settle()

    await openView('Table bloat')
    expect(screen.getByRole('heading', { name: 'No table bloat estimates' })).toBeInTheDocument()
    await openView('Index bloat')
    expect(screen.getByRole('heading', { name: 'No index bloat estimates' })).toBeInTheDocument()
    expect(screen.queryByText('never_analysed')).not.toBeInTheDocument()
    expect(screen.queryByText('0 B')).not.toBeInTheDocument()
  })

  it('UI-INST-054 gates the exact measurement on T1 and states the extension requirement', async () => {
    const { container } = renderRelations({
      tables: response([item({ n_live_tup: 100 })]),
      indexes: response([item({ indexrelname: 'orders_pkey' })]),
      bloat: bloatResponse([item({ bloat_bytes: 2048, method: 'estimate', object_kind: 'table' })]),
      currentTier: 'T0',
    })
    await settle()
    await openView('Table bloat')

    expect(
      screen.getByRole('button', { name: 'Measure exactly: public.orders with pgstattuple' }),
    ).toBeDisabled()
    expect(screen.getByRole('status')).toHaveTextContent(
      'Requires T1 permission; current tier is T0.',
    )
    expect(screen.getByText(/pglens never installs extensions/)).toBeInTheDocument()

    vi.useRealTimers()
    await expectNoA11yViolations(container)
  })

  it('UI-INST-055 runs pgstattuple on the table through the agent and refreshes the bloat list', async () => {
    const bodies: unknown[] = []
    let bloatRequests = 0
    server.use(
      ok('getInstanceTables', response([item({ n_live_tup: 100 })])),
      ok('getInstanceIndexes', response([item({ indexrelname: 'orders_pkey' })])),
      bloatByKind(
        bloatResponse([
          item({ datname: 'app', bloat_bytes: 2048, method: 'estimate', object_kind: 'table' }),
          item({
            datname: 'app',
            relname: 'orders_archive',
            indexrelname: 'orders_archive_pkey',
            object_kind: 'index',
            method: 'estimate',
          }),
        ]),
        () => {
          bloatRequests += 1
        },
      ),
      http.post('*/api/v1/instances/:id/commands', async ({ request }) => {
        bodies.push(await request.json())
        return HttpResponse.json({ command_id: COMMAND_ID }, { status: 202 })
      }),
      http.get('*/api/v1/commands/:id', () =>
        HttpResponse.json({ command_id: COMMAND_ID, state: 'done', result: { table_len: 8192 } }),
      ),
    )
    renderWithProviders(<RelationsSection instanceId={INSTANCE_ID} currentTier="T1" />, {
      route: `/instances/${INSTANCE_ID}`,
    })

    expect(screen.getByRole('status', { name: /Loading Tables/i })).toBeInTheDocument()
    await settle()
    await openView('Table bloat')
    vi.useRealTimers()
    const measure = screen.getByRole('button', {
      name: 'Measure exactly: public.orders with pgstattuple',
    })
    expect(
      screen.queryByRole('button', { name: /public\.orders_archive exactly/ }),
    ).not.toBeInTheDocument()
    const before = bloatRequests
    fireEvent.click(measure)

    await waitFor(() =>
      expect(screen.getByText('Command succeeded and its result is ready.')).toBeInTheDocument(),
    )
    expect(bodies).toEqual([
      { kind: 'pgstattuple', args: { schema: 'public', relation: 'orders', datname: 'app' } },
    ])
    await waitFor(() => expect(bloatRequests).toBeGreaterThan(before))
  })

  it('UI-INST-059 surfaces the agent rejection when pgstattuple is missing', async () => {
    renderRelations({
      bloat: bloatResponse([item({ bloat_bytes: 2048, method: 'estimate', object_kind: 'table' })]),
    })
    server.use(
      http.post('*/api/v1/instances/:id/commands', () =>
        HttpResponse.json({ command_id: COMMAND_ID }, { status: 202 }),
      ),
      http.get('*/api/v1/commands/:id', () =>
        HttpResponse.json({
          command_id: COMMAND_ID,
          state: 'failed',
          error:
            'pgstattuple extension is not installed in database "app"; pglens does not install it',
        }),
      ),
    )
    await settle()
    await openView('Table bloat')
    vi.useRealTimers()
    fireEvent.click(
      screen.getByRole('button', { name: 'Measure exactly: public.orders with pgstattuple' }),
    )

    await waitFor(() =>
      expect(
        screen.getByText(
          'Command failed: pgstattuple extension is not installed in database "app"; pglens does not install it',
        ),
      ).toBeInTheDocument(),
    )
  })

  it('UI-INST-056 renders unknown relation values and exercises table sorting', async () => {
    renderRelations({
      tables: response([
        item({
          schemaname: null,
          relname: 'orders',
          n_live_tup: null,
          n_dead_tup: 2,
          dead_ratio: null,
          total_bytes: null,
          seq_scan_rate: null,
          ts: null,
        }),
        item({
          schemaname: 'public',
          relname: '',
          n_live_tup: 7,
          n_dead_tup: 1,
          dead_ratio: 0.1,
          total_bytes: 2048,
          seq_scan_rate: 3,
          ts: OBSERVED_AT,
        }),
      ]),
      indexes: response([
        item({
          schemaname: null,
          relname: 'orders',
          indexrelname: 'orders_pkey',
          idx_scan_rate: 3,
          index_bytes: null,
          is_unique: true,
          is_primary: false,
          is_valid: true,
          ts: null,
        }),
        item({
          schemaname: 'public',
          relname: '',
          indexrelname: '',
          idx_scan_rate: 'unknown',
          index_bytes: 2048,
          is_unique: null,
          is_primary: null,
          is_valid: null,
          ts: '',
        }),
      ]),
      bloat: bloatResponse([
        item({
          schemaname: null,
          relname: 'orders',
          indexrelname: null,
          object_kind: 'table',
          real_bytes: null,
          expected_bytes: null,
          bloat_bytes: null,
          bloat_ratio: null,
          method: 'estimate',
          ts: null,
        }),
      ]),
    })
    await settle()

    expect(screen.getAllByText('orders').length).toBeGreaterThan(0)
    expect(screen.getAllByLabelText('not measured').length).toBeGreaterThan(0)

    const liveTuples = screen.getByRole('button', { name: 'Sort Tables by Live tuples' })
    fireEvent.click(liveTuples)
    fireEvent.click(liveTuples)
    fireEvent.click(screen.getByRole('button', { name: 'Sort Tables by Relation' }))

    await openView('Indexes')
    expect(screen.getAllByText('yes').length).toBeGreaterThan(0)
    expect(screen.getByText('no')).toBeInTheDocument()
    await openView('Table bloat')
    expect(screen.getAllByLabelText('not measured').length).toBeGreaterThan(0)
  })

  it('UI-INST-057 renders a retryable error when table relations fail', async () => {
    server.use(
      ok('getInstanceIndexes', response()),
      ok('getInstanceBloat', bloatResponse()),
      http.get('/api/v1/instances/:id/tables', () =>
        HttpResponse.json({ message: 'table relations unavailable' }, { status: 500 }),
      ),
    )
    renderWithProviders(<RelationsSection instanceId={INSTANCE_ID} currentTier="T1" />, {
      route: `/instances/${INSTANCE_ID}`,
    })
    await settle()

    expect(screen.getAllByRole('alert')).toHaveLength(1)
    expect(screen.getByRole('alert')).toHaveTextContent('Could not load table relations.')
    fireEvent.click(screen.getByRole('button', { name: 'Retry table relations' }))
    await settle()
    expect(screen.getAllByRole('alert')).toHaveLength(1)
  })

  it('UI-INST-058 shows scan rates, the database and the newest maintenance of each table', async () => {
    renderRelations({
      tables: response([
        item({
          datname: 'app',
          n_live_tup: 100,
          seq_scan_rate: 0.02,
          idx_scan_rate: 4.5,
          last_vacuum_at: '2026-08-27T01:00:00Z',
          last_autovacuum_at: '2026-08-27T01:40:00Z',
          last_analyze_at: '2026-08-27T01:50:00Z',
          last_autoanalyze_at: '2026-08-27T01:41:00Z',
        }),
        item({ datname: 'reporting', relname: 'events', n_live_tup: 5 }),
      ]),
      indexes: response([
        item({ datname: 'app', indexrelname: 'orders_pkey', idx_scan_rate: 12.5 }),
      ]),
    })
    await settle()

    const tables = screen.getByRole('table', { name: 'Tables' })
    const orders = within(tables).getByRole('row', { name: /public\.orders/ })
    expect(orders).toHaveTextContent('app')
    expect(orders).toHaveTextContent('0.02/s')
    expect(orders).toHaveTextContent('4.5/s')
    // How long ago in the cell, the exact time in its title.
    expect(within(orders).getByTitle('2026-08-27 01:40:00 UTC (auto)')).toHaveTextContent(
      /ago \(auto\)$/,
    )
    expect(within(orders).getByTitle('2026-08-27 01:50:00 UTC (manual)')).toHaveTextContent(
      /ago \(manual\)$/,
    )
    const events = within(tables).getByRole('row', { name: /public\.events/ })
    expect(events).toHaveTextContent('reporting')
    expect(within(events).getAllByTitle(/since the statistics were reset/)).toHaveLength(2)

    fireEvent.click(screen.getByRole('button', { name: 'Sort Tables by Last vacuum' }))
    fireEvent.click(screen.getByRole('button', { name: 'Sort Tables by Last analyze' }))
    expect(within(tables).getAllByRole('row')).toHaveLength(3)

    await openView('Indexes')
    const indexes = screen.getByRole('table', { name: 'Indexes' })
    expect(within(indexes).getByRole('row', { name: /orders_pkey/ })).toHaveTextContent('13/s')
  })

  it('UI-INST-067 names the skipped tables and says their bloat is unknown, even with no estimate', async () => {
    renderRelations({
      bloat: bloatResponse([], {
        skipped_tables: 3,
        skipped_relations: [{ datname: 'app', schemaname: 'public', relname: 'secrets' }],
      }),
    })
    await settle()
    await openView('Table bloat')

    expect(screen.getByText(/3 tables have no bloat estimate/)).toBeInTheDocument()
    expect(screen.getByText(/Largest: app: public\.secrets and 2 more\./)).toBeInTheDocument()
    expect(screen.getByText(/Their bloat is unknown, not zero\./)).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'No table bloat estimates' })).toBeInTheDocument()
  })

  it('UI-INST-068 splits bloat into a table panel and an index panel, each with its own rows', async () => {
    renderRelations({
      bloat: bloatResponse([
        item({ datname: 'app', object_kind: 'table', bloat_bytes: 2048, method: 'estimate' }),
        item({
          datname: 'app',
          object_kind: 'index',
          indexrelname: 'orders_pkey',
          bloat_bytes: 512,
          method: 'estimate',
        }),
      ]),
    })
    await settle()

    await openView('Table bloat')
    const tables = screen.getByRole('table', { name: 'Table bloat estimates' })
    expect(within(tables).getByRole('row', { name: /public\.orders/ })).toBeInTheDocument()
    expect(within(tables).queryByText('orders_pkey')).not.toBeInTheDocument()
    await openView('Index bloat')
    const indexes = screen.getByRole('table', { name: 'Index bloat estimates' })
    expect(within(indexes).getByRole('row', { name: /orders_pkey/ })).toBeInTheDocument()
    expect(
      within(indexes).getByRole('button', { name: 'Sort Index bloat estimates by Index' }),
    ).toBeInTheDocument()
    expect(within(indexes).queryByRole('button', { name: /with pgstattuple/ })).toBeNull()
  })

  it('UI-INST-069 shows the last scan of each index or why it is unknown, and sorts by it', async () => {
    renderRelations({
      indexes: response([
        item({
          indexrelname: 'orders_pkey',
          idx_scan_rate: 3,
          last_scan_at: '2026-08-26T08:30:00Z',
          last_scan_status: 'scanned',
        }),
        item({
          indexrelname: 'orders_archive_idx',
          idx_scan_rate: 0,
          last_scan_at: '2026-08-25T07:00:00Z',
          last_scan_status: 'scanned',
        }),
        item({
          indexrelname: 'orders_status_idx',
          idx_scan_rate: 0,
          last_scan_at: null,
          last_scan_status: 'never_since_reset',
        }),
        item({
          indexrelname: 'orders_legacy_idx',
          idx_scan_rate: null,
          last_scan_at: null,
          last_scan_status: 'not_available',
        }),
      ]),
    })
    await settle()
    await openView('Indexes')

    const indexes = screen.getByRole('table', { name: 'Indexes' })
    const scanned = within(indexes).getByRole('row', { name: /orders_pkey/ })
    expect(within(scanned).getByTitle(/2026-08-26 08:30:00 UTC/)).toHaveTextContent(/ago$/)
    expect(within(indexes).getByRole('row', { name: /orders_status_idx/ })).toHaveTextContent(
      'never since reset',
    )
    expect(within(indexes).getByRole('row', { name: /orders_legacy_idx/ })).toHaveTextContent(
      'not available',
    )
    expect(
      within(indexes).getByTitle('No scan of this index since the statistics were reset.'),
    ).toBeInTheDocument()

    const sortByLastScan = within(indexes).getByRole('button', {
      name: 'Sort Indexes by Last scan',
    })
    fireEvent.click(sortByLastScan)
    expect(sortByLastScan).toHaveAttribute('aria-pressed', 'true')
    const names = ['orders_pkey', 'orders_archive_idx', 'orders_status_idx', 'orders_legacy_idx']
    const order = within(indexes)
      .getAllByRole('row')
      .slice(1)
      .map((row) => names.find((name) => row.textContent?.includes(name)))
    expect(order).toEqual([
      'orders_archive_idx',
      'orders_pkey',
      'orders_status_idx',
      'orders_legacy_idx',
    ])
  })
})

describe('RelationsSection table controls', () => {
  it('TBL-UI-103 relations-tables pages, searches, filters and sorts a relation list', async () => {
    renderRelations({
      tables: response(
        seq(25).map((n, index) =>
          item({
            relname: `t_${n}`,
            datname: index < 4 ? 'crm' : 'app',
            n_live_tup: (index + 1) * 10,
            n_dead_tup: index + 1,
          }),
        ),
      ),
    })
    await settle()
    const name = 'Tables'
    const relations = () =>
      dataRows(name).map((row) => within(row).getByRole('rowheader').textContent)

    expect(dataRows(name)).toHaveLength(20)
    // The server's ranking, most dead rows first, is the default order.
    expect(relations()[0]).toBe('public.t_25')
    searchTable(name, 't_2')
    expect(dataRows(name)).toHaveLength(6)
    searchTable(name, '')
    filterTable(name, 'Database', 'crm')
    expect(relations()).toEqual(['public.t_04', 'public.t_03', 'public.t_02', 'public.t_01'])
    filterTable(name, 'Database', '')
    sortTable(name, 'Live tuples', 'ascending')
    expect(relations()[0]).toBe('public.t_01')
    fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
    expect(dataRows(name)).toHaveLength(5)
  })
})
