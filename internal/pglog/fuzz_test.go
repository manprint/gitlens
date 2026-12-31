package pglog

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// FuzzSplitAndParse feeds any bytes to the whole path of a log file. The log
// holds client text, so no input may panic, and every read must be bounded:
// Split never uses more bytes than it got, a record is never longer than the
// cut, and reading the rest from where it stopped finds nothing twice.
func FuzzSplitAndParse(f *testing.F) {
	const maxLine = 512
	for _, seed := range []string{
		`{"timestamp":"2026-11-21 07:08:11.123 UTC","pid":7,"error_severity":"ERROR","state_code":"40P01","message":"deadlock detected","query_id":-12}` + "\n",
		`{"timestamp":"2026-11-21 07:08:11 UTC","message":"cut \u00e`,
		`{"timestamp":"2026-11-21 07:08:11 UTC","message":"duration: 12.5 ms  plan:\n{\"Query Text\": \"SELECT 1\", \"Plan\": {\"Node Type\": \"Result\"}}"}` + "\n",
		"2026-11-21 07:08:11.123 UTC,u,d,7,,s.1,3,,,,0,LOG,00000,\"automatic vacuum of table \"\"a.b.c\"\": index scans: 1\npages: 1 removed, 2 remain, 3 scanned\",,,,,,,,,app\n",
		"2026-11-21 07:08:11 UTC,u,d,7,,s.1,3,,,,0,ERROR,42601,\"an open quote\n",
		"\r\n\x00\n\"\"\",\n",
	} {
		f.Add([]byte(seed), false)
		f.Add([]byte(seed), true)
	}
	f.Fuzz(func(t *testing.T, data []byte, csv bool) {
		format := FormatJSON
		if csv {
			format = FormatCSV
		}
		in := bytes.Clone(data)
		recs, used := Split(format, data, maxLine)
		if !bytes.Equal(in, data) {
			t.Fatal("Split changed its input")
		}
		if used < 0 || used > len(data) {
			t.Fatalf("used %d of %d bytes", used, len(data))
		}
		if again, n := Split(format, data[used:], maxLine); used < len(data) && (n != 0 || again.Len() != 0) {
			t.Fatalf("the bytes left unread gave %d records", again.Len())
		}
		var entries []Entry
		for _, line := range recs.JSON {
			if len(line) > maxLine {
				t.Fatalf("a line of %d bytes was not cut", len(line))
			}
			e, err := ParseJSONLine(line, time.UTC)
			if err == nil && e.Time.IsZero() {
				t.Fatalf("an entry without a time: %q", line)
			}
			entries = append(entries, e)
		}
		for _, fields := range recs.CSV {
			for _, field := range fields {
				if len(field) > maxLine {
					t.Fatalf("a field of %d bytes was not cut", len(field))
				}
			}
			e, err := ParseCSVRecord(fields, time.UTC)
			if err == nil && e.Time.IsZero() {
				t.Fatalf("an entry without a time: %q", fields)
			}
			entries = append(entries, e)
		}
		for _, e := range entries {
			_ = Classify(e)
			if run, ok := ParseAutovacuum(e.Message); ok && run.Kind != "vacuum" && run.Kind != "analyze" {
				t.Fatalf("kind %q", run.Kind)
			}
			if plan, err := ParseAutoExplain(e.Message); err == nil && !bytes.HasPrefix(plan.Plan, []byte("[")) {
				t.Fatalf("a plan that is no EXPLAIN output: %q", plan.Plan)
			}
			if !csv && !utf8.ValidString(e.Message) {
				t.Fatalf("a message that is no UTF-8: %q", e.Message)
			}
			if strings.HasPrefix(e.Severity, "\"") && !csv {
				t.Fatalf("a severity still quoted: %q", e.Severity)
			}
		}
	})
}
