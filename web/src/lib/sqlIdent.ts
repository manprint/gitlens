/**
 * The keywords of pg_get_keywords() with category R or T on PostgreSQL 13 to
 * 19: they cannot be used as an unquoted name. The twin of internal/sqlident.
 */
const RESERVED_WORDS: ReadonlySet<string> = new Set(
  (
    'all analyse analyze and any array as asc asymmetric authorization binary both case cast ' +
    'check collate collation column concurrently constraint create cross current_catalog ' +
    'current_date current_role current_schema current_time current_timestamp current_user ' +
    'default deferrable desc distinct do else end except false fetch for foreign freeze from ' +
    'full grant group having ilike in initially inner intersect into is isnull join lateral ' +
    'leading left like limit localtime localtimestamp natural not notnull null offset on only ' +
    'or order outer overlaps placing primary references returning right select session_user ' +
    'similar some symmetric system_user table tablesample then to trailing true union unique ' +
    'user using variadic verbose when where window with'
  ).split(' '),
)

const PLAIN_IDENTIFIER = /^[a-z_][a-z0-9_$]*$/

/** An identifier as psql takes it: bare when it is plain lower case, quoted otherwise. */
export function quoteIdent(name: string): string {
  return PLAIN_IDENTIFIER.test(name) && !RESERVED_WORDS.has(name)
    ? name
    : `"${name.replaceAll('"', '""')}"`
}
