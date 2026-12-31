import type { ReactElement } from 'react'

import { screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { catalogue } from '@/test/fixtures/getAdvisorRules'
import { base as windows } from '@/test/fixtures/getAdvisorWindows'
import { all as channels } from '@/test/fixtures/getNotificationChannels'
import { base as retention } from '@/test/fixtures/getRetention'
import { ok, status } from '@/test/msw/handlers'
import { server } from '@/test/msw/server'
import { flushNetwork } from '@/test/network'
import { renderWithProviders } from '@/test/render'

import { AdvisorPanel } from './AdvisorPanel'
import { NotificationsPanel } from './NotificationsPanel'
import { RetentionPanel } from './RetentionPanel'

interface Panel {
  name: string
  operation: string
  body: unknown
  element: ReactElement
  route: string
  /** The element that must survive the failed refresh. */
  kept: () => HTMLElement
}

const PANELS: Panel[] = [
  {
    name: 'advisor rules',
    operation: 'getAdvisorRules',
    body: catalogue,
    element: <AdvisorPanel />,
    route: '/settings?tab=advisor',
    kept: () => screen.getByRole('table', { name: 'Advisor rules' }),
  },
  {
    name: 'observation windows',
    operation: 'getAdvisorWindows',
    body: windows,
    element: <AdvisorPanel />,
    route: '/settings?tab=advisor&view=windows',
    kept: () => screen.getByRole('textbox', { name: 'Unused-index history' }),
  },
  {
    name: 'notification channels',
    operation: 'getNotificationChannels',
    body: channels,
    element: <NotificationsPanel />,
    route: '/settings?tab=notifications',
    kept: () => screen.getByTestId('notification-channel-slack'),
  },
  {
    name: 'retention',
    operation: 'getRetention',
    body: retention,
    element: <RetentionPanel />,
    route: '/settings?tab=retention',
    kept: () => screen.getAllByRole('table')[0]!,
  },
]

// One failed poll used to replace the panel with an error, together with what
// the operator was typing in it.
describe('a failed refresh of a settings panel', () => {
  it.each(PANELS)('UI-SET-070 keeps the $name on screen', async (panel) => {
    server.use(ok(panel.operation, panel.body))
    const view = renderWithProviders(panel.element, { route: panel.route })
    await flushNetwork()
    const before = panel.kept()

    server.use(status(panel.operation, 503))
    await view.queryClient.invalidateQueries()
    await flushNetwork()

    expect(
      view.queryClient
        .getQueryCache()
        .getAll()
        .some((query) => query.state.error),
    ).toBe(true)
    expect(panel.kept()).toBe(before)
  })
})
