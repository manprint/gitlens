package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/manprint/pglens/internal/redact"
)

// FuzzGuardScanners feeds any text to the scanners the EXPLAIN guard reads SQL
// with. The text of a statement, of a function body or of a deparsed plan comes
// from the monitored database: no input may panic or hang, and a call written
// before the text is found whatever follows it.
func FuzzGuardScanners(f *testing.F) {
	for _, seed := range []string{
		`SELECT public.f(1), "Odd ""Name"" ".g ( $1 ) FROM t WHERE a = 'it''s' -- f(`,
		`SELECT $tag$ f() $tag$, E'\'', U&'\0041', b'1', 1e5, now()::date /* /* nested */ h() */`,
		`SELECT a FROM t WHERE x = $1 AND y = $2; DROP TABLE t`,
		`BEGIN EXECUTE format('SELECT %I()', name); PERFORM pg_sleep(1); END`,
		`/* c */ WITH x AS (SELECT 1) SELECT * FROM x`,
		"SELECT '\x00\xff",
		`(cost > '1'::numeric) AND (name ~~ 'a%'::text)`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		for _, deparsed := range []bool{false, true} {
			refs := scanCalls("fuzz_probe(1) "+text, deparsed)
			if !slices.ContainsFunc(refs, func(r funcRef) bool { return r.Name == "fuzz_probe" }) {
				t.Fatalf("deparsed %v: the call before %q is lost: %v", deparsed, text, refs)
			}
			facts := scanCode("fuzz_probe(1) "+text, deparsed)
			if !slices.Contains(facts.functionNames(), "fuzz_probe") {
				t.Fatalf("deparsed %v: the code before %q lost its call: %v", deparsed, text, facts)
			}
		}
		if n := placeholderCount(text); n < 0 {
			t.Fatalf("%d placeholders in %q", n, text)
		}
		if one, ok := singleStatement(text); ok && !strings.Contains(text, one) {
			t.Fatalf("the statement %q is not in %q", one, text)
		}
		if keyword := firstSQLKeyword(text); strings.ToUpper(keyword) != keyword {
			t.Fatalf("keyword %q of %q", keyword, text)
		}
		if masked := maskConstants(text); maskConstants(masked) != masked {
			t.Fatalf("masking twice changes %q: %q", masked, maskConstants(masked))
		}
		_ = redact.MayHoldCredential(text)
	})
}
