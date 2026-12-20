package logs

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	testUser     = "stoga-bot"
	testPassword = "SENTINEL-logs-password"
)

var (
	testStart = time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	testEnd   = testStart.Add(time.Hour)
)

// fakeServer answers like VictoriaLogs behind vmauth: it checks the login, then serves the bodies by path.
func fakeServer(t *testing.T, status int, bodies map[string]string) (*Client, *[]*http.Request) {
	t.Helper()
	var got []*http.Request
	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Clone(r.Context()))
		if u, p, ok := r.BasicAuth(); !ok || u != testUser || p != testPassword {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if status == http.StatusFound {
			http.Redirect(w, r, "http://"+r.Host+"/elsewhere", http.StatusFound)
			return
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "error body with "+testPassword) // The client must not pass it on.
			return
		}
		_, _ = io.WriteString(w, bodies[r.URL.Path])
	}))
	httpClient := srv.Client() // Sets srv.URL.
	c, err := New(srv.URL+"/", testUser, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	httpClient.CheckRedirect = c.http.CheckRedirect
	c.http = httpClient
	return c, &got
}

func TestClientQuery(t *testing.T) {
	t.Parallel()
	c, reqs := fakeServer(t, http.StatusOK, map[string]string{"/select/logsql/query": `{"_time":"2026-12-19T00:30:00Z","host":"srv-a","service":"synapse","_msg":"started","extra":"x"}
{"_time":"2026-12-19T00:10:00Z","host":"srv-a","unit":"ssh.service","level":"error","_msg":"denied"}
`})
	q := query{services: []string{"synapse"}, start: testStart, end: testEnd, limit: 50}

	got, err := c.query(t.Context(), q)

	if err != nil {
		t.Fatalf("query() error = %v", err)
	}
	want := []entry{
		{Time: "2026-12-19T00:30:00Z", Host: "srv-a", Service: "synapse", Msg: "started"},
		{Time: "2026-12-19T00:10:00Z", Host: "srv-a", Unit: "ssh.service", Level: "error", Msg: "denied"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("query() = %+v, want %+v", got, want)
	}
	r := (*reqs)[0]
	if r.Method != http.MethodGet || r.URL.Query().Get("query") != q.logsQL() || r.URL.Query().Get("start") != "2026-12-19T00:00:00Z" {
		t.Errorf("request = %s %s", r.Method, r.URL)
	}
}

func TestClientFieldValues(t *testing.T) {
	t.Parallel()
	c, reqs := fakeServer(t, http.StatusOK, map[string]string{
		"/select/logsql/field_values": `{"values":[{"value":"synapse","hits":10},{"value":"jellyfin","hits":3}]}`,
	})

	got, err := c.fieldValues(t.Context(), "service", testStart, testEnd)

	if err != nil || !slices.Equal(got, []string{"jellyfin", "synapse"}) {
		t.Errorf("fieldValues() = %q, %v; want sorted names", got, err)
	}
	q := (*reqs)[0].URL.Query()
	if q.Get("field") != "service" || q.Get("query") != "*" || q.Get("end") != "2026-12-19T01:00:00Z" {
		t.Errorf("request = %s", (*reqs)[0].URL)
	}
}

func TestClientErrorsHideSecrets(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{name: "login refused", status: http.StatusUnauthorized, wantErr: "log server refused the login"},
		{name: "forbidden", status: http.StatusForbidden, wantErr: "log server refused the login"},
		{name: "server error", status: http.StatusInternalServerError, wantErr: "log server answered 500"},
		{name: "not JSON", status: http.StatusOK, body: "<html>" + testPassword, wantErr: "read log server reply"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := fakeServer(t, tt.status, map[string]string{"/select/logsql/query": tt.body})
			if tt.status == http.StatusUnauthorized {
				c.password = "wrong"
			}

			_, err := c.query(t.Context(), query{start: testStart, end: testEnd, limit: 1})

			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("query() error = %v, want %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), testPassword) || strings.Contains(err.Error(), "<html>") {
				t.Errorf("error %q passes on the reply or the password", err)
			}
		})
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	c, reqs := fakeServer(t, http.StatusFound, nil)

	_, err := c.query(t.Context(), query{start: testStart, end: testEnd, limit: 1})

	if err == nil || !strings.Contains(err.Error(), "log server answered 302") || len(*reqs) != 1 {
		t.Errorf("query() error = %v after %d requests; want the 302 and no second request", err, len(*reqs))
	}
}

func TestClientRefusesHugeReply(t *testing.T) {
	t.Parallel()
	line := `{"_msg":"` + strings.Repeat("a", 1<<20) + `"}` + "\n"
	c, _ := fakeServer(t, http.StatusOK, map[string]string{"/select/logsql/query": strings.Repeat(line, maxReplyBytes>>20+1)})

	if _, err := c.query(t.Context(), query{start: testStart, end: testEnd, limit: 1}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("query() error = %v, want too large", err)
	}
}

func TestClientTransportErrorHidesURL(t *testing.T) {
	t.Parallel()
	c, err := New("http://127.0.0.1:1", testUser, testPassword)
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.query(t.Context(), query{text: []string{"secret-text"}, start: testStart, end: testEnd, limit: 1})

	if err == nil || strings.Contains(err.Error(), "secret-text") || strings.Contains(err.Error(), "127.0.0.1:1/select") {
		t.Errorf("query() error = %v, want one without the request URL", err)
	}
}

func TestNewRefusesBadURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		url  string
	}{
		{name: "empty", url: ""},
		{name: "no scheme", url: "logs.example.org"},
		{name: "other scheme", url: "ftp://logs.example.org"},
		{name: "credentials", url: "http://u:" + testPassword + "@logs.example.org"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := New(tt.url, testUser, testPassword)
			if err == nil || strings.Contains(err.Error(), testPassword) {
				t.Errorf("New(%q) error = %v, want one without the password", tt.url, err)
			}
		})
	}
}
