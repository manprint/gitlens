// @vitest-environment node
import { ESLint } from 'eslint'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

const WEB_ROOT = resolve(__dirname, '../..')

describe('untranslated literal scan', () => {
  it('UI-I18N-007-01 the literal rule covers the plan 007 feature folders logs and workbook', async () => {
    const eslint = new ESLint({ cwd: WEB_ROOT })
    for (const file of [
      'src/features/logs/LogsPage.tsx',
      'src/features/logs/LogClassSummary.tsx',
      'src/features/workbook/WorkbookPage.tsx',
      'src/features/workbook/VariantEditor.tsx',
    ]) {
      const config = (await eslint.calculateConfigForFile(resolve(WEB_ROOT, file))) as {
        rules?: Record<string, unknown>
      }
      const setting = config.rules?.['pglens/no-literal-string']
      const level: unknown = Array.isArray(setting) ? (setting as unknown[])[0] : setting
      expect([2, 'error'], file).toContain(level)
    }
  })

  it('UI-I18N-007-02 a table noun in scope is text, an HTML scope is not', async () => {
    const eslint = new ESLint({ cwd: WEB_ROOT })
    // A file of the project, as the parser is type-aware; only the text below is linted.
    const file = resolve(WEB_ROOT, 'src/features/findings/FindingsTable.tsx')
    const lint = async (code: string) =>
      (await eslint.lintText(code, { filePath: file }))[0]?.messages.filter(
        (m) => m.ruleId === 'pglens/no-literal-string',
      ) ?? []
    const html = await lint('export function P() {\n  return <th scope="col">{null}</th>\n}\n')
    expect(html).toEqual([])
    const noun = await lint(
      'declare function T(p: { scope: string }): null\nexport function P() {\n  return <T scope="findings" />\n}\n',
    )
    expect(noun.map((m) => m.message)).toEqual([
      expect.stringContaining('"findings" is visible text'),
    ])
    // Type-aware linting builds the TypeScript program on the first call: 6–7 s on CI.
  }, 30000)
})
