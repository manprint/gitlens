package harness

import (
	"fmt"
	"strings"
	"testing"
)

// spyT records failures instead of failing, so a test can prove the invariant
// both fires and stays quiet at the right times.
type spyT struct {
	errors []string
	fatals []string
	logs   []string
}

func (s *spyT) Helper() {}
func (s *spyT) Logf(format string, args ...any) {
	s.logs = append(s.logs, fmt.Sprintf(format, args...))
}
func (s *spyT) Errorf(format string, args ...any) {
	s.errors = append(s.errors, fmt.Sprintf(format, args...))
}
func (s *spyT) Fatalf(format string, args ...any) {
	s.fatals = append(s.fatals, fmt.Sprintf(format, args...))
}

const healthyExposition = `# HELP pglens_series_total distinct metric series currently tracked for the instance (I-8 cardinality budget)
# TYPE pglens_series_total gauge
pglens_series_total{instance_id="11111111-1111-1111-1111-111111111111"} 412
pglens_series_total{instance_id="22222222-2222-2222-2222-222222222222"} 88
# HELP pglens_check_error_total check scrapes that reported an error, by instance and check name
# TYPE pglens_check_error_total counter
pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 0
# HELP pglens_check_ok_total check scrapes that completed without an error, by instance and check name
# TYPE pglens_check_ok_total counter
pglens_check_ok_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 14
# HELP pglens_agent_clock_skew_seconds most recently observed agent/server clock skew
# TYPE pglens_agent_clock_skew_seconds gauge
pglens_agent_clock_skew_seconds 0
`

func TestAssertMetricInvariants_PassesOnAHealthyExposition(t *testing.T) {
	spy := &spyT{}
	AssertMetricInvariants(spy, healthyExposition, DefaultMetricBudget())
	if len(spy.errors) != 0 {
		t.Errorf("a healthy exposition failed: %s", strings.Join(spy.errors, "; "))
	}
}

// I-8 is the invariant the suite documented as unreachable for the whole life
// of the project, because the counter behind it did not exist. It exists now.
func TestAssertMetricInvariants_FailsOnCardinalityBlowup(t *testing.T) {
	spy := &spyT{}
	budget := DefaultMetricBudget()
	budget.MaxSeriesPerInstance = 100
	AssertMetricInvariants(spy, healthyExposition, budget)
	if len(spy.errors) != 1 {
		t.Fatalf("expected exactly the one over-budget instance to fail, got %d: %v", len(spy.errors), spy.errors)
	}
	if !strings.Contains(spy.errors[0], "I-8") || !strings.Contains(spy.errors[0], "412") {
		t.Errorf("failure does not name the invariant and the offending value: %s", spy.errors[0])
	}
}

// wire.Result.Error was carried from the agent and read by nothing for
// months, which is how stat_statements failed every single scrape invisibly.
// The shape that proves it is "errored, and never once succeeded".
func TestAssertMetricInvariants_FailsOnACheckThatNeverSucceeds(t *testing.T) {
	exposition := strings.NewReplacer(
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 0`,
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 37`,
		`pglens_check_ok_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 14`,
		`pglens_check_ok_total{instance_id="11111111-1111-1111-1111-111111111111",check="settings"} 14`,
	).Replace(healthyExposition)

	spy := &spyT{}
	AssertMetricInvariants(spy, exposition, DefaultMetricBudget())
	if len(spy.errors) != 1 {
		t.Fatalf("a check erroring on every scrape did not fail the scenario: %v", spy.errors)
	}
	if !strings.Contains(spy.errors[0], "stat_statements") || !strings.Contains(spy.errors[0], "37") {
		t.Errorf("failure does not name the check and the count: %s", spy.errors[0])
	}
}

// The counterpart, and the reason the success counter had to exist at all: a
// scenario that fails over a primary, partitions a link or restarts a
// container makes every check against that instance report one error. Holding
// the suite to "no check ever errored" fails every fault-injection scenario in
// it — which is exactly what happened on the first run after this invariant
// was wired up, on SYS-UI-001, with eleven checks each reporting one error and
// the browser assertions all green.
// A check whose single scrape of the scenario landed inside a deliberate
// fault window is indistinguishable, by counter alone, from one that has never
// worked. One error is not evidence; a broken check fails repeatedly.
func TestAssertMetricInvariants_DoesNotJudgeACheckOnASingleError(t *testing.T) {
	exposition := strings.NewReplacer(
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 0`,
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="io"} 1`,
		`pglens_check_ok_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 14`,
		`pglens_check_ok_total{instance_id="11111111-1111-1111-1111-111111111111",check="settings"} 14`,
	).Replace(healthyExposition)

	spy := &spyT{}
	AssertMetricInvariants(spy, exposition, DefaultMetricBudget())
	if len(spy.errors) != 0 {
		t.Errorf("a single unexplained check error failed the scenario: %v", spy.errors)
	}
	if len(spy.logs) != 1 || !strings.Contains(spy.logs[0], "io") {
		t.Errorf("the skipped judgement was not logged: %v", spy.logs)
	}
}

// A check that works on one instance and fails on every scrape of another is
// broken on that instance. The working instance must not hide it.
func TestAssertMetricInvariants_FailsWhenOneInstanceNeverSucceeds(t *testing.T) {
	const other = "22222222-2222-2222-2222-222222222222"
	exposition := strings.NewReplacer(
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 0`,
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 0
pglens_check_error_total{instance_id="`+other+`",check="stat_statements"} 37
pglens_check_ok_total{instance_id="`+other+`",check="stat_statements"} 0`,
	).Replace(healthyExposition)

	spy := &spyT{}
	AssertMetricInvariants(spy, exposition, DefaultMetricBudget())
	if len(spy.errors) != 1 {
		t.Fatalf("a check failing on one instance was hidden by another instance succeeding: %v", spy.errors)
	}
	if !strings.Contains(spy.errors[0], other) || !strings.Contains(spy.errors[0], "37") {
		t.Errorf("failure does not name the instance and the count: %s", spy.errors[0])
	}
}

func TestAssertMetricInvariants_ToleratesACheckThatErroredAndRecovered(t *testing.T) {
	exposition := strings.Replace(healthyExposition,
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 0`,
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 1`, 1)

	spy := &spyT{}
	AssertMetricInvariants(spy, exposition, DefaultMetricBudget())
	if len(spy.errors) != 0 {
		t.Errorf("a check that errored during a fault window and recovered failed the scenario: %v", spy.errors)
	}
}

// A scenario that deliberately breaks a check for its whole duration — a
// permission tier below what the check needs, an absent extension — must be
// able to say so, because there is no success to recover to.
func TestAssertMetricInvariants_HonoursAllowedCheckErrors(t *testing.T) {
	exposition := strings.NewReplacer(
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 0`,
		`pglens_check_error_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 5`,
		`pglens_check_ok_total{instance_id="11111111-1111-1111-1111-111111111111",check="stat_statements"} 14`,
		`pglens_check_ok_total{instance_id="11111111-1111-1111-1111-111111111111",check="settings"} 14`,
	).Replace(healthyExposition)

	budget := DefaultMetricBudget()
	budget.AllowedCheckErrors = map[string]bool{"stat_statements": true}
	spy := &spyT{}
	AssertMetricInvariants(spy, exposition, budget)
	if len(spy.errors) != 0 {
		t.Errorf("an explicitly allowed check error failed the scenario: %v", spy.errors)
	}
}

func TestParseCheckMetric(t *testing.T) {
	got := parseCheckMetric(healthyExposition, "pglens_check_ok_total")
	if len(got) != 1 {
		t.Fatalf("parsed %d samples, want 1: %+v", len(got), got)
	}
	if got[0].instance != "11111111-1111-1111-1111-111111111111" || got[0].check != "stat_statements" || got[0].value != 14 {
		t.Errorf("sample = %+v", got[0])
	}
	// A line without the instance label is not a sample of this shape.
	if n := len(parseCheckMetric(`pglens_check_ok_total{check="settings"} 14`, "pglens_check_ok_total")); n != 0 {
		t.Errorf("a single-label line parsed %d samples, want 0", n)
	}
}

// The positive control for the I-8 check: a /metrics body without the series
// family proves nothing about the budget, so it must fail rather than pass by
// having nothing to judge. A proxy answering 200 with an HTML page looks like
// this.
func TestAssertMetricInvariants_FailsWithoutTheSeriesFamily(t *testing.T) {
	var withoutFamily []string
	for _, line := range strings.Split(healthyExposition, "\n") {
		if !strings.Contains(line, "pglens_series_total") {
			withoutFamily = append(withoutFamily, line)
		}
	}
	cases := map[string]string{
		"empty body":          "",
		"html page":           "<html><body>ok</body></html>",
		"no family in output": strings.Join(withoutFamily, "\n"),
	}
	for name, exposition := range cases {
		spy := &spyT{}
		AssertMetricInvariants(spy, exposition, DefaultMetricBudget())
		if len(spy.errors) != 1 || !strings.Contains(spy.errors[0], "pglens_series_total") {
			t.Errorf("%s: an exposition without the series family passed the I-8 check: %v", name, spy.errors)
		}
	}
}

// A replica that has just restarted, or has never pushed, declares the family
// and reports no samples. That is a true state, and it must not fail the
// budget: the header is what shows the body is the pglens exposition.
func TestAssertMetricInvariants_PassesOnAnInstanceWithNoSeriesYet(t *testing.T) {
	var headersOnly []string
	for _, line := range strings.Split(healthyExposition, "\n") {
		if !strings.HasPrefix(line, "pglens_series_total{") {
			headersOnly = append(headersOnly, line)
		}
	}
	spy := &spyT{}
	AssertMetricInvariants(spy, strings.Join(headersOnly, "\n"), DefaultMetricBudget())
	if len(spy.errors) != 0 {
		t.Errorf("a restarted instance with the family declared but no samples failed the I-8 check: %v", spy.errors)
	}
	if len(spy.logs) != 1 || !strings.Contains(spy.logs[0], "no series yet") {
		t.Errorf("the instance judged on no samples without saying so: %v", spy.logs)
	}
}

func TestParseLabelledMetric(t *testing.T) {
	got := parseLabelledMetric(healthyExposition, "pglens_series_total")
	if len(got) != 2 {
		t.Fatalf("parsed %d samples, want 2: %+v", len(got), got)
	}
	if got[0].label != "11111111-1111-1111-1111-111111111111" || got[0].value != 412 {
		t.Errorf("first sample = %+v", got[0])
	}
	if n := len(parseLabelledMetric(healthyExposition, "pglens_missing_total")); n != 0 {
		t.Errorf("an absent family parsed %d samples, want 0", n)
	}
	// HELP/TYPE lines and unlabelled families must never be mistaken for samples.
	if n := len(parseLabelledMetric(healthyExposition, "pglens_agent_clock_skew_seconds")); n != 0 {
		t.Errorf("an unlabelled family parsed %d samples, want 0", n)
	}
	// A malformed value is skipped rather than parsed as zero, which would
	// silently turn a broken exposition into a passing budget check.
	if n := len(parseLabelledMetric(`pglens_series_total{instance_id="x"} not-a-number`, "pglens_series_total")); n != 0 {
		t.Errorf("a malformed sample parsed %d samples, want 0", n)
	}
}
