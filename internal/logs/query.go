package logs

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type query struct {
	hosts, services, units []string
	levels                 []string
	text, exclude          []string
	start, end             time.Time
	limit                  int
}

func (q query) logsQL() string {
	var parts []string
	for _, f := range []struct {
		field  string
		values []string
	}{{"host", q.hosts}, {"service", q.services}, {"unit", q.units}, {"level", q.levels}} {
		if len(f.values) > 0 {
			parts = append(parts, f.field+":in("+quoteAll(f.values, ", ")+")")
		}
	}
	if len(q.text) > 0 {
		parts = append(parts, quoteAll(q.text, " "))
	}
	if len(q.exclude) > 0 {
		parts = append(parts, "NOT ("+quoteAll(q.exclude, " ")+")")
	}
	filter := "*"
	if len(parts) > 0 {
		filter = strings.Join(parts, " ")
	}
	return filter + " | sort by (_time) desc | limit " + strconv.Itoa(q.limit) +
		" | fields _time, host, service, unit, level, _msg"
}

func (q query) params() url.Values {
	return url.Values{
		"query": {q.logsQL()},
		"start": {q.start.UTC().Format(time.RFC3339Nano)},
		"end":   {q.end.UTC().Format(time.RFC3339Nano)},
	}
}

// quoteAll quotes each value as a LogsQL string literal, which reads escapes the way Go does.
func quoteAll(values []string, sep string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	return strings.Join(quoted, sep)
}

// parseTerms splits text into words and "quoted phrases".
func parseTerms(s string) ([]string, error) {
	var terms []string
	var cur strings.Builder
	inPhrase := false
	flush := func() {
		if cur.Len() > 0 {
			terms = append(terms, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == '"':
			flush()
			inPhrase = !inPhrase
		case !inPhrase && (r == ' ' || r == '\t' || r == '\n'):
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	if inPhrase {
		return nil, errors.New(`a "quoted phrase" is not closed`)
	}
	flush()
	return terms, nil
}
