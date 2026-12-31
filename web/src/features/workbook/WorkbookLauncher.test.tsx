import { fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw/http'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { server } from '@/test/msw/server'
import { renderWithProviders } from '@/test/render'

import WorkbookLauncher from './WorkbookLauncher'

const INSTANCE = '22222222-2222-4222-8222-222222222222'

const book = {
  workbook_id: '33333333-3333-4333-8333-333333333333',
  instance_id: INSTANCE,
  queryid: '42',
  database: 'app',
  name: 'nested loop',
  notes: '',
  created_at: '2026-10-01T10:00:00Z',
  updated_at: '2026-10-01T10:00:00Z',
  variants: [],
}

function open(datname?: string) {
  renderWithProviders(
    <WorkbookLauncher
      instanceId={INSTANCE}
      queryid="42"
      {...(datname === undefined ? {} : { datname })}
    />,
  )
  fireEvent.click(screen.getByRole('button', { name: 'Tuning workbook' }))
}

beforeEach(() => {
  vi.useRealTimers()
})

describe('WorkbookLauncher', () => {
  it('lists the workbooks of the statement in its database', async () => {
    server.use(
      http.get('*/api/v1/workbooks', () =>
        HttpResponse.json({ workbooks: [book, { ...book, workbook_id: 'x', database: 'crm' }] }),
      ),
    )
    open('app')
    expect(await screen.findByRole('link', { name: 'nested loop' })).toHaveAttribute(
      'href',
      `/instances/${INSTANCE}/queries/42/workbooks/${book.workbook_id}`,
    )
    expect(screen.getAllByRole('link')).toHaveLength(1)
  })

  it('says that the list is loading, then that it failed, never that there is none', async () => {
    server.use(
      http.get('*/api/v1/workbooks', () =>
        HttpResponse.json({ error: 'query failed', detail: 'boom' }, { status: 400 }),
      ),
    )
    open()
    expect(screen.getByRole('status')).toHaveTextContent('Loading the workbooks…')
    expect(await screen.findByRole('alert')).toHaveTextContent('boom')
    expect(screen.queryByText('No workbook yet for this statement.')).toBeNull()
  })
})
