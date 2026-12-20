package logs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/agent"
)

var (
	testNow  = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	helsinki = time.FixedZone("EET", 2*3600)
)

func searchTool(t *testing.T, c *Client) agent.Tool {
	t.Helper()
	tools := c.Tools(func() time.Time { return testNow }, helsinki)
	if len(tools) != 1 || tools[0].Name != "search_logs" {
		t.Fatalf("Tools() = %v, want search_logs", tools)
	}
	return tools[0]
}

func TestSearchSchema(t *testing.T) {
	t.Parallel()
	c, _ := fakeServer(t, http.StatusOK, nil)
	tl := searchTool(t, c)
	var schema struct {
		Type                 string         `json:"type"`
		Properties           map[string]any `json:"properties"`
		AdditionalProperties *bool          `json:"additionalProperties"`
	}
	if err := json.Unmarshal(tl.Schema, &schema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties || tl.Description == "" {
		t.Errorf("schema = %s", tl.Schema)
	}
	for _, f := range []string{"hosts", "services", "units", "level", "text", "exclude", "since", "from", "to", "limit"} {
		if schema.Properties[f] == nil {
			t.Errorf("schema lacks %s", f)
		}
	}
}

func TestSearchOutput(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("ä", maxMsgRunes+5)
	c, reqs := fakeServer(t, http.StatusOK, map[string]string{"/select/logsql/query": `{"_time":"2026-12-19T11:30:00.123456Z","host":"srv-a","service":"synapse","_msg":"` + long + `"}
{"_time":"2026-12-19T11:10:00Z","host":"srv-b","unit":"ssh.service","level":"error","_msg":"denied"}
`})

	out, err := searchTool(t, c).Run(t.Context(), json.RawMessage(`{"services":["synapse"],"limit":2}`))

	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	var got searchOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	want := []lineOutput{
		{Time: "2026-12-19T13:30:00.123+02:00", Host: "srv-a", Service: "synapse", Msg: strings.Repeat("ä", maxMsgRunes) + cutMarker},
		{Time: "2026-12-19T13:10:00.000+02:00", Host: "srv-b", Unit: "ssh.service", Level: "error", Msg: "denied"},
	}
	if !slices.Equal(got.Lines, want) || got.Truncated {
		t.Errorf("output = %+v, want %+v and not truncated", got, want)
	}
	q := (*reqs)[0].URL.Query()
	if q.Get("start") != "2026-12-19T11:00:00Z" || q.Get("end") != "2026-12-19T12:00:00Z" || !strings.Contains(q.Get("query"), "| limit 3 |") {
		t.Errorf("request = %s, want the last hour and one line over the limit", (*reqs)[0].URL)
	}
}

func TestSearchTruncated(t *testing.T) {
	t.Parallel()
	threeLines := `{"_time":"2026-12-19T11:03:00Z","_msg":"c"}
{"_time":"2026-12-19T11:02:00Z","_msg":"b"}
{"_time":"2026-12-19T11:01:00Z","_msg":"a"}
`
	tests := []struct {
		name          string
		input         string
		wantLines     int
		wantTruncated bool
	}{
		{name: "more lines than the limit", input: `{"limit":2}`, wantLines: 2, wantTruncated: true},
		{name: "exactly the limit", input: `{"limit":3}`, wantLines: 3},
		{name: "fewer lines than the limit", input: `{"limit":4}`, wantLines: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := fakeServer(t, http.StatusOK, map[string]string{"/select/logsql/query": threeLines})

			out, err := searchTool(t, c).Run(t.Context(), json.RawMessage(tt.input))

			var got searchOutput
			if err != nil || json.Unmarshal([]byte(out), &got) != nil {
				t.Fatalf("Run() = %s, %v", out, err)
			}
			if len(got.Lines) != tt.wantLines || got.Truncated != tt.wantTruncated || got.Lines[0].Msg != "c" {
				t.Errorf("output = %+v, want %d lines from the newest, truncated %v", got, tt.wantLines, tt.wantTruncated)
			}
		})
	}
}

func TestSearchWindow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		input     string
		wantStart string
		wantEnd   string
		wantLimit string
	}{
		{name: "defaults", input: `{}`, wantStart: "2026-12-19T11:00:00Z", wantEnd: "2026-12-19T12:00:00Z", wantLimit: "| limit 51 |"},
		{name: "since", input: `{"since":"6h"}`, wantStart: "2026-12-19T06:00:00Z", wantEnd: "2026-12-19T12:00:00Z"},
		{name: "seven days", input: `{"since":"168h"}`, wantStart: "2026-12-12T12:00:00Z", wantEnd: "2026-12-19T12:00:00Z"},
		{name: "from only", input: `{"from":"2026-12-19T03:00:00+02:00"}`, wantStart: "2026-12-19T01:00:00Z", wantEnd: "2026-12-19T12:00:00Z"},
		{name: "from and to", input: `{"from":"2026-12-18T22:00:00Z","to":"2026-12-19T02:00:00Z","limit":200}`,
			wantStart: "2026-12-18T22:00:00Z", wantEnd: "2026-12-19T02:00:00Z", wantLimit: "| limit 201 |"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, reqs := fakeServer(t, http.StatusOK, nil)

			if _, err := searchTool(t, c).Run(t.Context(), json.RawMessage(tt.input)); err != nil {
				t.Fatalf("Run() error = %v", err)
			}

			q := (*reqs)[0].URL.Query()
			if q.Get("start") != tt.wantStart || q.Get("end") != tt.wantEnd || !strings.Contains(q.Get("query"), tt.wantLimit) {
				t.Errorf("request = %s", (*reqs)[0].URL)
			}
		})
	}
}

func TestSearchLevelMatchesWorse(t *testing.T) {
	t.Parallel()
	c, reqs := fakeServer(t, http.StatusOK, nil)

	if _, err := searchTool(t, c).Run(t.Context(), json.RawMessage(`{"level":"warning"}`)); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if q := (*reqs)[0].URL.Query().Get("query"); !strings.HasPrefix(q, `level:in("emerg", "alert", "crit", "error", "warning") |`) {
		t.Errorf("query = %s", q)
	}
}

func TestSearchRejectsInputBeforeCallingServer(t *testing.T) {
	t.Parallel()
	eleven := `["a","b","c","d","e","f","g","h","i","j","k"]`
	tests := []struct {
		name  string
		input string
	}{
		{name: "unknown field", input: `{"query":"*"}`},
		{name: "not an object", input: `"*"`},
		{name: "too many hosts", input: `{"hosts":` + eleven + `}`},
		{name: "too many services", input: `{"services":` + eleven + `}`},
		{name: "empty name", input: `{"units":[""]}`},
		{name: "services and units", input: `{"services":["a"],"units":["b"]}`},
		{name: "unknown level", input: `{"level":"fatal"}`},
		{name: "worst level", input: `{"level":"emerg"}`},
		{name: "debug level", input: `{"level":"debug"}`},
		{name: "unclosed phrase", input: `{"text":"\"db down"}`},
		{name: "unclosed exclude phrase", input: `{"exclude":"\"x"}`},
		{name: "bad since", input: `{"since":"7d"}`},
		{name: "negative since", input: `{"since":"-1h"}`},
		{name: "since over seven days", input: `{"since":"169h"}`},
		{name: "since with from", input: `{"since":"1h","from":"2026-12-19T00:00:00Z"}`},
		{name: "to without from", input: `{"to":"2026-12-19T00:00:00Z"}`},
		{name: "bad from", input: `{"from":"yesterday"}`},
		{name: "from after to", input: `{"from":"2026-12-19T02:00:00Z","to":"2026-12-19T01:00:00Z"}`},
		{name: "window over seven days", input: `{"from":"2026-12-01T00:00:00Z","to":"2026-12-09T00:00:00Z"}`},
		{name: "limit over 200", input: `{"limit":201}`},
		{name: "negative limit", input: `{"limit":-1}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, reqs := fakeServer(t, http.StatusOK, nil)

			if _, err := searchTool(t, c).Run(t.Context(), json.RawMessage(tt.input)); err == nil {
				t.Error("Run() error = nil, want an error")
			}
			if len(*reqs) != 0 {
				t.Errorf("server called %d times, want none", len(*reqs))
			}
		})
	}
}

func TestSearchNamesKnownNames(t *testing.T) {
	t.Parallel()
	c, reqs := fakeServer(t, http.StatusOK, map[string]string{
		"/select/logsql/query":        "",
		"/select/logsql/field_values": `{"values":[{"value":"synapse","hits":10},{"value":"stoga-bot","hits":3}]}`,
	})

	out, err := searchTool(t, c).Run(t.Context(), json.RawMessage(`{"services":["matrix-synapse","synapse"]}`))

	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(out, "no service matrix-synapse") || !strings.Contains(out, "known services: stoga-bot, synapse") {
		t.Errorf("output = %s, want the unknown name and the known ones", out)
	}
	if len(*reqs) != 2 || (*reqs)[1].URL.Query().Get("field") != "service" {
		t.Errorf("requests = %d, want the search and one field_values call", len(*reqs))
	}
}

func TestSearchKnownNamesAtCapAreIncomplete(t *testing.T) {
	t.Parallel()
	values := make([]string, maxNames)
	for i := range values {
		values[i] = fmt.Sprintf(`{"value":"srv-%03d","hits":1}`, i)
	}
	c, _ := fakeServer(t, http.StatusOK, map[string]string{
		"/select/logsql/field_values": `{"values":[` + strings.Join(values, ",") + `]}`,
	})

	out, err := searchTool(t, c).Run(t.Context(), json.RawMessage(`{"hosts":["srv-999"]}`))

	if err != nil || strings.Contains(out, "no host srv-999") || !strings.Contains(out, "host srv-999 is not among the first 200 known hosts") {
		t.Errorf("Run() = %.200s, %v; want a note that the list is incomplete", out, err)
	}
}

func TestSearchEmptyWithKnownNamesHasNoNote(t *testing.T) {
	t.Parallel()
	c, _ := fakeServer(t, http.StatusOK, map[string]string{
		"/select/logsql/field_values": `{"values":[{"value":"synapse","hits":10}]}`,
	})

	out, err := searchTool(t, c).Run(t.Context(), json.RawMessage(`{"services":["synapse"],"text":"nothing"}`))

	if err != nil || out != `{"lines":[]}` {
		t.Errorf("Run() = %s, %v; want no lines and no note", out, err)
	}
}

func TestSearchHidesPassword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		status int
	}{
		{name: "login refused", status: http.StatusUnauthorized},
		{name: "server error", status: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := fakeServer(t, tt.status, nil)
			var logs bytes.Buffer
			ctx := zerolog.New(&logs).WithContext(t.Context())

			out, err := searchTool(t, c).Run(ctx, json.RawMessage(`{}`))

			if err == nil || strings.Contains(out+err.Error()+logs.String(), testPassword) {
				t.Errorf("output %q, error %v, logs %q; want an error without the password", out, err, logs.String())
			}
		})
	}
}

func TestSearchRedactsPassword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		input  string
		bodies map[string]string
	}{
		{
			name:   "in a line",
			input:  `{}`,
			bodies: map[string]string{"/select/logsql/query": `{"host":"srv-` + testPassword + `","_msg":"login with ` + testPassword + ` failed"}`},
		},
		{
			name:   "in a known name",
			input:  `{"services":["nope"]}`,
			bodies: map[string]string{"/select/logsql/field_values": `{"values":[{"value":"` + testPassword + `","hits":1}]}`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := fakeServer(t, http.StatusOK, tt.bodies)

			out, err := searchTool(t, c).Run(t.Context(), json.RawMessage(tt.input))

			if err != nil || strings.Contains(out, testPassword) || !strings.Contains(out, "[redacted]") {
				t.Errorf("Run() = %s, %v; want the password redacted", out, err)
			}
		})
	}
}

func TestSearchIsAudited(t *testing.T) {
	t.Parallel()
	c, _ := fakeServer(t, http.StatusOK, map[string]string{"/select/logsql/query": `{"host":"srv-a","_msg":"user secret-line"}`})
	var logs bytes.Buffer
	ctx := zerolog.New(&logs).WithContext(t.Context())

	if _, err := searchTool(t, c).Run(ctx, json.RawMessage(`{"hosts":["srv-a"],"text":"user"}`)); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	var got struct {
		Message string   `json:"message"`
		Hosts   []string `json:"hosts"`
		Text    string   `json:"text"`
		Lines   int      `json:"lines"`
	}
	if err := json.Unmarshal(logs.Bytes(), &got); err != nil {
		t.Fatalf("log %q: %v", logs.String(), err)
	}
	if got.Message != "logs searched" || !slices.Equal(got.Hosts, []string{"srv-a"}) || got.Text != "user" || got.Lines != 1 {
		t.Errorf("log = %s", logs.String())
	}
	if strings.Contains(logs.String(), "secret-line") {
		t.Errorf("log %s contains a returned line", logs.String())
	}
}
