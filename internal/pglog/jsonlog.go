package pglog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// jsonRecord holds the jsonlog keys pglog reads; any other key is ignored.
type jsonRecord struct {
	Timestamp       string `json:"timestamp"`
	User            string `json:"user"`
	DBName          string `json:"dbname"`
	PID             int    `json:"pid"`
	SessionID       string `json:"session_id"`
	LineNum         int64  `json:"line_num"`
	ErrorSeverity   string `json:"error_severity"`
	StateCode       string `json:"state_code"`
	Message         string `json:"message"`
	Detail          string `json:"detail"`
	Hint            string `json:"hint"`
	Context         string `json:"context"`
	Statement       string `json:"statement"`
	ApplicationName string `json:"application_name"`
	BackendType     string `json:"backend_type"`
	QueryID         int64  `json:"query_id"`
}

// ParseJSONLine reads one jsonlog line. A line cut at MaxLineBytes is no
// JSON object any more: the fields before the cut still give an Entry, its last
// text cut where the line was, together with ErrBadRecord. Any other line that
// is not a jsonlog object gives none: the rest of a line whose start was read
// before holds client text, and its words say nothing about the server.
func ParseJSONLine(line []byte, loc *time.Location) (Entry, error) {
	var r jsonRecord
	if err := json.Unmarshal(line, &r); err != nil {
		bad := fmt.Errorf("%w: %w", ErrBadRecord, err)
		cut, ok := salvageJSON(line)
		if !ok {
			return Entry{}, bad
		}
		e, _ := cut.entry(loc)
		return e, bad
	}
	return r.entry(loc)
}

// salvageJSON reads the fields before the point where a jsonlog line was cut.
// It is false for a line that holds no jsonlog timestamp, which comes first.
func salvageJSON(line []byte) (jsonRecord, bool) {
	dec := json.NewDecoder(bytes.NewReader(line))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return jsonRecord{}, false
	}
	fields := map[string]json.RawMessage{}
	for {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			break
		}
		at := dec.InputOffset()
		var value json.RawMessage
		if err := dec.Decode(&value); err == nil {
			fields[key] = value
			continue
		}
		rest := bytes.TrimLeft(line[at:], ": \t")
		if text, ok := bytes.CutPrefix(rest, []byte(`"`)); ok {
			fields[key] = closeCutString(text)
		}
		break
	}
	var r jsonRecord
	raw, err := json.Marshal(fields)
	if err != nil {
		return jsonRecord{}, false
	}
	// A field of another type is left out; the others are still read.
	_ = json.Unmarshal(raw, &r)
	return r, r.Timestamp != ""
}

// closeCutString is the JSON string of text, whose end was cut. An escape
// sequence the cut left incomplete, at most 12 bytes, is dropped with it.
func closeCutString(text []byte) json.RawMessage {
	for drop := 0; drop < 12 && drop <= len(text); drop++ {
		var s string
		if json.Unmarshal(slices.Concat([]byte(`"`), text[:len(text)-drop], []byte(`"`)), &s) != nil {
			continue
		}
		if raw, err := json.Marshal(strings.TrimRight(s, "\uFFFD")); err == nil {
			return raw
		}
	}
	return json.RawMessage(`""`)
}

func (r jsonRecord) entry(loc *time.Location) (Entry, error) {
	e := Entry{
		User:            r.User,
		Database:        r.DBName,
		PID:             r.PID,
		SessionID:       r.SessionID,
		LineNum:         r.LineNum,
		Severity:        r.ErrorSeverity,
		SQLState:        r.StateCode,
		Message:         r.Message,
		Detail:          r.Detail,
		Hint:            r.Hint,
		Context:         r.Context,
		Statement:       r.Statement,
		ApplicationName: r.ApplicationName,
		BackendType:     r.BackendType,
		QueryID:         r.QueryID,
	}
	t, err := ParseTime(r.Timestamp, loc)
	if err != nil {
		return e, fmt.Errorf("%w: timestamp %q: %w", ErrBadRecord, r.Timestamp, err)
	}
	e.Time = t
	return e, nil
}
