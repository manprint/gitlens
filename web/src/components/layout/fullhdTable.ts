/**
 * Full HD table density classes (D26), shared by `DataTable` and `SimpleTable`.
 * Every rule applies from 1600 px only; below it the tables keep their
 * existing responsive layout (I-7).
 */

export const FULLHD_TABLE = 'w-full border-collapse text-sm'
/**
 * Fixed layout, so per-column widths hold and nothing scrolls sideways at 1920:
 * only for a table whose columns carry width or truncation hints (an unhinted
 * fixed table would split its columns equally).
 */
export const FULLHD_FIXED = 'min-[1600px]:table-fixed min-[1600px]:min-w-(--table-min)'
/** One compact line per row: the `--table-row-h` token (28 px). */
export const FULLHD_ROW = 'min-[1600px]:h-(--table-row-h)'
// Inline badges, buttons and chips align to the top of the 20 px line, so their
// baseline does not stretch the line box and the row stays 28 px. A small
// qualifier (`text-xs`) takes the 20 px line height, so it sits on the same line
// as the figure instead of above it. Content never spills into the next column of
// the fixed layout: it is clipped with an ellipsis (a free-text column also sets
// `truncate`, so its full text is in the title).
export const FULLHD_CELL =
  'min-[1600px]:px-2 min-[1600px]:py-1 min-[1600px]:align-middle min-[1600px]:[&_*]:align-top min-[1600px]:[&_.text-xs]:leading-5 min-[1600px]:overflow-hidden min-[1600px]:text-ellipsis'
export const FULLHD_HEADER_CELL = 'min-[1600px]:px-2 min-[1600px]:py-1'
/** A free-text cell: one line with an ellipsis; the full text is in its `title`. */
export const FULLHD_TRUNCATE = 'min-[1600px]:block min-[1600px]:truncate'
/**
 * A page of 50 or 100 rows scrolls inside its card, under the sticky header. Below
 * 1600 px the card stops at 80 % of the screen (unchanged); from 1600 px it stops
 * where the page chrome (shell header, page header, tabs, toolbar, pager,
 * padding) ends, so the page itself never scrolls (D26).
 */
export const FULLHD_BOX_CAP =
  'bg-card relative max-h-[80vh] min-[1600px]:max-h-[calc(100vh-26rem)] overflow-auto rounded-lg border'

/**
 * Narrowest width (rem) at which a column header keeps its longest word, the two
 * sort buttons and the hint inside its own cell: padding, about 0.5 rem per
 * uppercase letter (0.8 for the wide M and W), 2.75 rem of sort buttons, 1.5 rem
 * of hint. A label with several
 * words wraps onto a second line below that; a declared column width never goes
 * below it, so a header never spills over the next column.
 */
export function headerMinRem(label: string, sortable: boolean, hinted: boolean): number {
  const longestWord = Math.max(
    0,
    ...label
      .split(/\s+/)
      .map((word) => (word.length * 5 + (word.match(/[mw]/gi)?.length ?? 0) * 3) / 10),
  )
  return 1 + longestWord + (sortable ? 2.75 : 0) + (hinted ? 1.5 : 0)
}

/** What a column without a width of its own (names, statements, free text) keeps at least. */
const FREE_COLUMN_MIN_REM = 9
/** The column of the button that opens a row's detail. */
const DETAIL_COLUMN_REM = 2

export interface ColumnSpace {
  label: string
  sortable: boolean
  hinted: boolean
  width?: string | undefined
}

/**
 * Narrowest width of a fixed table: its declared widths plus a readable minimum for
 * the columns that share what is left. The fixed layout gives those columns nothing
 * when the declared widths already fill the screen (1600 to about 1850 px), so below
 * this width the table scrolls sideways inside its card instead of hiding them.
 */
export function tableMinRem(columns: readonly ColumnSpace[], detail = false): number {
  return columns.reduce(
    (sum, { label, sortable, hinted, width }) => {
      const declared = width?.endsWith('rem') ? Number.parseFloat(width) : FREE_COLUMN_MIN_REM
      return sum + Math.max(declared, headerMinRem(label, sortable, hinted))
    },
    detail ? DETAIL_COLUMN_REM : 0,
  )
}

/** The width class of a header cell: the declared width, at least `--col-min`. */
export const FULLHD_COLUMN_WIDTH = 'min-[1600px]:w-[max(var(--col-w),var(--col-min))]'

/**
 * The content of a header cell: label, sort buttons and hint on one line, the
 * label wrapping when the cell is narrower than all three.
 */
export const HEADER_CONTENT =
  'inline-flex max-w-full items-center gap-1 [&>:not(:first-child)]:shrink-0'
/** The label of a header cell: it may wrap (the cell itself does not). */
export const HEADER_LABEL = 'text-left leading-4 whitespace-normal'
