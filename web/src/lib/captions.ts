/** The captions in the console language; the English catalogue is captionCatalog.ts. */

import { domainText } from '@/i18n/store'

import {
  CAPTIONS,
  columnHelp,
  type CaptionEntry,
  type CaptionId,
  type ColumnHelpId,
} from './captionCatalog'

export {
  CAPTIONS,
  columnHelp,
  type CaptionEntry,
  type CaptionId,
  type ColumnHelpId,
} from './captionCatalog'

const OPTIONAL_FIELDS = ['unit', 'window', 'howToRead', 'thresholds'] as const

/** The caption in the console language (plan 006 F4); a field English lacks stays absent. */
export function captionOf(id: CaptionId): CaptionEntry {
  const english: CaptionEntry = CAPTIONS[id]
  const entry: CaptionEntry = {
    what: domainText(english.what, (domain) => domain.captions[id].what),
    source: domainText(english.source, (domain) => domain.captions[id].source),
  }
  for (const field of OPTIONAL_FIELDS) {
    const text = english[field]
    if (text !== undefined) entry[field] = domainText(text, (domain) => domain.captions[id][field])
  }
  return entry
}

/** A column header hint in the console language. */
export function columnHelpOf(id: ColumnHelpId): string {
  return domainText(columnHelp[id], (domain) => domain.columnHelp[id])
}
