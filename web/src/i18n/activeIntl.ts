/**
 * The Intl locale of the console language, the default of the lib/format
 * formatters. The store sets it when the language changes. It imports nothing,
 * so the formatters also load under plain Node (the Playwright specs), where
 * the store cannot: its catalogs come from Vite globs and a JSON registry.
 */

let current = 'en-US'

export function activeIntl(): string {
  return current
}

export function setActiveIntl(intl: string): void {
  current = intl
}
