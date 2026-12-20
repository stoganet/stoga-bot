package logs

import (
	"slices"
	"testing"
	"time"
)

const tail = ` | sort by (_time) desc | limit 50 | fields _time, host, service, unit, level, _msg`

func TestLogsQL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		q    query
		want string
	}{
		{name: "no filters", q: query{limit: 50}, want: `*` + tail},
		{name: "one host", q: query{hosts: []string{"srv-a"}, limit: 50}, want: `host:in("srv-a")` + tail},
		{
			name: "every field",
			q: query{
				hosts: []string{"srv-a", "srv-b"}, services: []string{"synapse"}, units: []string{"ssh.service"},
				levels: []string{"emerg", "error"}, text: []string{"timeout", "db down"}, exclude: []string{"UFW BLOCK"}, limit: 50,
			},
			want: `host:in("srv-a", "srv-b") service:in("synapse") unit:in("ssh.service") level:in("emerg", "error") ` +
				`"timeout" "db down" NOT ("UFW BLOCK")` + tail,
		},
		{name: "exclude only", q: query{exclude: []string{"a", "b"}, limit: 50}, want: `NOT ("a" "b")` + tail},
		{
			name: "hostile values stay quoted",
			q:    query{services: []string{`x") OR *`}, text: []string{`" | delete`, "a\nb\\"}, limit: 50},
			want: `service:in("x\") OR *") "\" | delete" "a\nb\\"` + tail,
		},
		{name: "other limit", q: query{limit: 7}, want: `* | sort by (_time) desc | limit 7 | fields _time, host, service, unit, level, _msg`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.q.logsQL(); got != tt.want {
				t.Errorf("logsQL() =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestParams(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 19, 1, 0, 0, 0, time.FixedZone("EET", 2*3600))
	q := query{start: start, end: start.Add(time.Hour), limit: 50}

	p := q.params()

	if got := p.Get("query"); got != q.logsQL() {
		t.Errorf("query = %q", got)
	}
	if p.Get("start") != "2026-12-18T23:00:00Z" || p.Get("end") != "2026-12-19T00:00:00Z" {
		t.Errorf("start, end = %q, %q; want UTC RFC 3339", p.Get("start"), p.Get("end"))
	}
}

func TestParseTerms(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      string
		want    []string
		wantErr bool
	}{
		{name: "empty", in: ""},
		{name: "spaces only", in: "   "},
		{name: "words", in: "timeout  db", want: []string{"timeout", "db"}},
		{name: "phrase", in: `"UFW BLOCK" igmp`, want: []string{"UFW BLOCK", "igmp"}},
		{name: "phrase inside word", in: `a"b c"d`, want: []string{"a", "b c", "d"}},
		{name: "empty phrase", in: `"" x`, want: []string{"x"}},
		{name: "punctuation kept", in: `error: 502`, want: []string{"error:", "502"}},
		{name: "unclosed quote", in: `"db down`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseTerms(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Errorf("parseTerms(%q) error = nil, want an error", tt.in)
				}
				return
			}
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("parseTerms(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
		})
	}
}
