import type { Page } from '@playwright/test'

import { expect, test } from './fixtures'
import { open, routeUrl, routeValues } from './fullhd_fit'
import { FULLHD_ROUTES } from './fullhd_routes'
import { liveTimeout } from './visual_helpers'

/**
 * Full HD, the start of the Full HD layout (1600 px, where its fixed tables have the least
 * room), and the narrow layout from a laptop down to a phone.
 */
const WIDTHS = [1920, 1600, 1280, 1024, 768, 390] as const
const LANGUAGES = ['en', 'it'] as const

/** The language of Settings › Preferences, for the pages opened from now on. */
async function storeLanguage(page: Page, code: string): Promise<void> {
  await page.evaluate((language) => {
    const raw = localStorage.getItem('pglens.preferences')
    const stored = raw ? (JSON.parse(raw) as Record<string, unknown>) : {}
    localStorage.setItem('pglens.preferences', JSON.stringify({ ...stored, language }))
  }, code)
}

/** What does not fit the open page at its current width. */
function widthProblems(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const problems: string[] = []
    const root = document.documentElement
    if (root.scrollWidth > root.clientWidth + 1)
      problems.push(`the page scrolls sideways by ${root.scrollWidth - root.clientWidth}px`)
    const title = document.querySelector('h1')?.getBoundingClientRect()
    // A title squeezed by the controls beside it breaks at every letter.
    if (!title || title.width < 60 || title.height > 120)
      problems.push(
        `the title is ${Math.round(title?.width ?? 0)}×${Math.round(title?.height ?? 0)}`,
      )
    for (const table of document.querySelectorAll('table')) {
      if (table.closest('.sr-only')) continue
      for (const cell of table.querySelectorAll('thead th')) {
        const right = cell.getBoundingClientRect().right
        const spill = Math.max(
          0,
          ...[...cell.querySelectorAll('*')].map((part) => {
            const box = part.getBoundingClientRect()
            return box.width > 1 ? box.right - right : 0
          }),
        )
        if (spill > 1.5)
          problems.push(
            `${table.getAttribute('aria-label') ?? 'table'}: the header "${(cell.textContent ?? '').trim()}" covers the next one by ${Math.round(spill)}px`,
          )
      }
    }
    return problems
  })
}

// WIDTH-E2E-001: the Full HD checks measure 1920 px only. In between, the columns without a
// declared width shrank to nothing (1600 px) and the title of a page with wide controls broke
// letter by letter (1024 px).
for (const language of LANGUAGES) {
  test(`WIDTH-E2E-001 ${language} every page fits every width: no sideways scroll, whole title, headers inside their columns`, async ({
    api,
    signedInPage: page,
  }) => {
    test.setTimeout(liveTimeout(0, FULLHD_ROUTES.length * 12_000))
    const values = await routeValues(api)
    const problems: string[] = []
    await page.goto('/settings')
    await storeLanguage(page, language)
    for (const route of FULLHD_ROUTES) {
      // The workbook route needs a workbook (I18N-E2E-001 makes one).
      if (route.kind === 'exempt' || route.path.includes(':workbookId')) continue
      await open(page, routeUrl(route, values), { width: WIDTHS[0], height: 1080 })
      for (const width of WIDTHS) {
        await page.setViewportSize({ width, height: 1080 })
        // The charts follow a resize on the next frames: retry before calling it a problem.
        await expect
          .poll(() => widthProblems(page), { timeout: 3_000 })
          .toEqual([])
          .catch(async () => {
            for (const problem of await widthProblems(page))
              problems.push(`${route.path} at ${width}px: ${problem}`)
          })
      }
    }
    await storeLanguage(page, 'en')
    expect(problems.join('\n')).toBe('')
  })
}
