package agent

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func scannedCalls(facts codeFacts) []string {
	names := make([]string, 0, len(facts.calls))
	for _, ref := range facts.calls {
		names = append(names, ref.Name)
	}
	return names
}

// A cast check like the isnumeric() many databases define calls nothing and
// runs no dynamic SQL: the guard admits it.
func TestScanCode_CastCheckIsPlain(t *testing.T) {
	facts := scanCode(`
DECLARE x NUMERIC;
BEGIN
    x = $1::NUMERIC;
    RETURN TRUE;
EXCEPTION WHEN others THEN
    RETURN FALSE;
END;`, false)
	require.Empty(t, facts.dynamic)
	require.Empty(t, facts.calls)
}

func TestScanCode_FindsCalls(t *testing.T) {
	facts := scanCode(`BEGIN PERFORM pg_advisory_lock(1); RETURN app.helper($1) + lower('x'); END`, false)
	require.Empty(t, facts.dynamic)
	require.Subset(t, scannedCalls(facts), []string{"pg_advisory_lock", "helper", "lower"})
}

func TestScanCode_FlagsDynamicSQL(t *testing.T) {
	cases := map[string]string{
		`BEGIN EXECUTE 'DROP TABLE ' || $1; END`:                                  "EXECUTE",
		`BEGIN execute format('select %s', $1); END`:                              "EXECUTE",
		`BEGIN COPY t TO '/tmp/out'; END`:                                         "COPY",
		`BEGIN DO $x$ BEGIN PERFORM 1; END $x$; END`:                              "DO",
		`BEGIN DO 'BEGIN PERFORM 1; END'; END`:                                    "DO",
		`BEGIN DO LANGUAGE plpgsql $$ BEGIN END $$; END`:                          "DO",
		`BEGIN RETURN QUERY EXECUTE 'SELECT 1'; END`:                              "EXECUTE",
		`SELECT 1 /* nothing */; EXECUTE /* x */ 'SELECT 2'`:                      "EXECUTE",
		`BEGIN INSERT INTO t VALUES (1) ON CONFLICT DO NOTHING; EXECUTE 'x'; END`: "EXECUTE",
	}
	for body, want := range cases {
		require.Equal(t, want, scanCode(body, false).dynamic, body)
	}
}

func TestScanCode_IgnoresKeywordsInStringsAndComments(t *testing.T) {
	for _, body := range []string{
		`BEGIN RAISE NOTICE 'execute copy do'; END`,
		`BEGIN -- execute this later
RETURN 1; END`,
		`BEGIN /* COPY t TO stdout */ RETURN 1; END`,
		`BEGIN INSERT INTO t VALUES (1) ON CONFLICT DO NOTHING; END`,
		`BEGIN INSERT INTO t VALUES (1) ON CONFLICT (id) DO UPDATE SET v = 2; END`,
		`SELECT "execute" FROM t`,
	} {
		require.Empty(t, scanCode(body, false).dynamic, body)
	}
}

func TestScanCode_WordsNameRelations(t *testing.T) {
	facts := scanCode(`SELECT a FROM App_View JOIN "Mixed" ON true`, false)
	require.Contains(t, facts.words, "app_view")
	require.Contains(t, facts.words, "Mixed")
}

// Each body hides a call of dblink_exec, or an anonymous block, from a lexer
// that reads PostgreSQL's text less than exactly.
func TestScanCode_HiddenCalls(t *testing.T) {
	calls := map[string]string{
		"carriage return ends a comment": "SELECT 1 -- note\r, dblink_exec('x')",
		"block comment before the paren": "SELECT dblink_exec /* note */ ('x')",
		"line comment before the paren":  "SELECT dblink_exec -- note\n ('x')",
		"vertical tab before the paren":  "SELECT dblink_exec\v('x')",
		"parts written apart":            "SELECT dblink . /* x */ dblink_exec ('x')",
		"escaped literal that goes on":   "SELECT E'a'\n'\\'' || dblink_exec('x')",
		"escaped literal with a comment": "SELECT E'a' -- note\n'\\'' || dblink_exec('x')",
		"range of a loop":                "BEGIN FOR i IN 1..dblink_exec('x') LOOP NULL; END LOOP; END",
		"range of a loop, schema":        "BEGIN FOR i IN 1..dblink.dblink_exec('x') LOOP NULL; END LOOP; END",
		"plain literal with a backslash": `SELECT '\' || dblink_exec('x')`,
		"plain literal on the next line": "SELECT 'a'\n'\\' || dblink_exec('x')",
		"decimal number before the call": "SELECT 1.5 + dblink_exec('x')",
		"quoted name":                    `SELECT "dblink_exec"('x')`,
	}
	for name, body := range calls {
		facts := scanCode(body, false)
		require.Contains(t, scannedCalls(facts), "dblink_exec", name)
	}
	require.Equal(t, []funcRef{{Schema: "dblink", Name: "dblink_exec"}}, scanCalls("SELECT dblink . /* x */ dblink_exec ('x')", false))

	dynamic := map[string]string{
		`SELECT U&"dblink\005fexec"('x')`:                                    unicodeName,
		`SELECT u&"dblink!005fexec" UESCAPE '!' ('x')`:                       unicodeName,
		`BEGIN SET LOCAL standard_conforming_strings = off; END`:             plainStringsOff,
		`BEGIN DO E'BEGIN PERFORM 1; END'; END`:                              "DO",
		`BEGIN DO U&'BEGIN PERFORM 1; END'; END`:                             "DO",
		"BEGIN DO -- note\n $$BEGIN PERFORM 1; END$$; END":                   "DO",
		`BEGIN INSERT INTO t VALUES (U&'a') ON CONFLICT (id) DO SELECT; END`: "",
		`BEGIN x := a & b; RETURN u & 1; END`:                                "",
	}
	for body, want := range dynamic {
		require.Equal(t, want, scanCode(body, false).dynamic, body)
	}
}

// (row).f calls f(row), so a name after a dot is kept apart for the functions
// that take a row.
func TestScanCode_AttributesAreKept(t *testing.T) {
	facts := scanCode(`SELECT (r).leak, r . "Leak2", t.*, 1.5, app.helper(r) FROM t r`, false)
	require.ElementsMatch(t, []string{"leak", "Leak2", "helper"}, facts.attrs)
	require.Subset(t, facts.functionNames(), []string{"leak", "Leak2", "helper"})
}

func TestCodeGraph_RowArgumentFunctionsAndLiteralSettings(t *testing.T) {
	fn := func(name, language, body string, rowArg bool) codeFunction {
		return codeFunction{catalogFunction: catalogFunction{Schema: "app", Name: name, Volatility: "s"}, Kind: "f", Language: language, Body: &body, RowArg: rowArg, PlainStrings: true}
	}
	g := newCodeGraph(nil, 18)
	g.addFunction(fn("reader", "sql", "SELECT (r).leak FROM app.t r", false))
	g.addFunction(fn("columns", "sql", "SELECT r.total FROM app.t r", false))
	g.addFunction(fn("leak", "plpython3u", "", true))
	g.addFunction(fn("total", "plpython3u", "", false))
	odd := fn("odd", "sql", "SELECT 1", false)
	odd.PlainStrings = false
	g.addFunction(odd)
	g.solve()
	hazard := func(name string) string { return g.hazard(catalogFunction{Schema: "app", Name: name}) }
	require.Contains(t, hazard("reader"), "calls app.leak(), which is written in plpython3u")
	require.Empty(t, hazard("columns"), "a column that shares its name with a function of no row is a column")
	require.Contains(t, hazard("odd"), "standard_conforming_strings")
}
