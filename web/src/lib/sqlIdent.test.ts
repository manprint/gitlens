import { describe, expect, it } from 'vitest'

import { quoteIdent } from './sqlIdent'

describe('quoteIdent', () => {
  it.each([
    ['orders', 'orders'],
    ['_x1$', '_x1$'],
    ['Orders', '"Orders"'],
    ['a"b', '"a""b"'],
    ['1a', '"1a"'],
    ['user', '"user"'],
    ['order', '"order"'],
    ['', '""'],
  ])('writes %s as %s', (name, expected) => {
    expect(quoteIdent(name)).toBe(expected)
  })
})
