import type { DomainTexts } from '../../domainTypes'

import { captions } from './captions'
import { checkSteps } from './checkSteps'
import { columnHelp } from './columnHelp'
import { events } from './events'
import { glossary } from './glossary'
import { needs, noNeeds, rules } from './rules'
import { units, unitsOne } from './units'

export const domain: DomainTexts = {
  captions,
  columnHelp,
  rules,
  needs,
  noNeeds,
  glossary,
  units,
  unitsOne,
  events,
  checkSteps,
}
