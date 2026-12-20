package logs

import (
	"bufio"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	requestTimeout = 30 * time.Second
	maxReplyBytes  = 8 << 20
	maxNames       = 200
)

type Client struct {
	base     *url.URL
	user     string
	password string
	http     *http.Client
}

type entry struct {
	Time    string `json:"_time"`
	Host    string `json:"host"`
	Service string `json:"service"`
	Unit    string `json:"unit"`
	Level   string `json:"level"`
	Msg     string `json:"_msg"`
}

func New(baseURL, user, password string) (*Client, error) {
	u, err := url.Parse(baseURL)
	// The parse error can quote the URL with its credentials, so it is not passed on.
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("log server URL must be an http or https URL without credentials")
	}
	// A redirect could carry the password onto another host or onto plain http, and VictoriaLogs never redirects.
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{base: u, user: user, password: password, http: hc}, nil
}

func (c *Client) query(ctx context.Context, q query) ([]entry, error) {
	var entries []entry
	err := c.get(ctx, "select/logsql/query", q.params(), func(r io.Reader) error {
		sc := bufio.NewScanner(r)
		sc.Buffer(nil, maxReplyBytes)
		for sc.Scan() {
			if len(sc.Bytes()) == 0 {
				continue
			}
			var e entry
			if err := jsonv2.Unmarshal(sc.Bytes(), &e); err != nil {
				return errors.New("read log server reply: not a JSON line")
			}
			entries = append(entries, e)
		}
		if err := sc.Err(); err != nil {
			return fmt.Errorf("read log server reply: %w", err)
		}
		return nil
	})
	return entries, err
}

// fieldValues returns the values the field has between start and end, sorted.
func (c *Client) fieldValues(ctx context.Context, field string, start, end time.Time) ([]string, error) {
	params := url.Values{
		"query": {"*"},
		"field": {field},
		"start": {start.UTC().Format(time.RFC3339Nano)},
		"end":   {end.UTC().Format(time.RFC3339Nano)},
		"limit": {fmt.Sprint(maxNames)},
	}
	var reply struct {
		Values []struct {
			Value string `json:"value"`
		} `json:"values"`
	}
	err := c.get(ctx, "select/logsql/field_values", params, func(r io.Reader) error {
		if err := jsonv2.UnmarshalRead(r, &reply); err != nil {
			return errors.New("read log server reply: not the expected JSON")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(reply.Values))
	for _, v := range reply.Values {
		if v.Value != "" {
			names = append(names, v.Value)
		}
	}
	slices.Sort(names)
	return names, nil
}

// get calls the API. Its errors carry neither the request URL, which holds the query, nor the reply body.
func (c *Client) get(ctx context.Context, path string, params url.Values, read func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	u := *c.base
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + path
	u.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("build log server request: %w", err)
	}
	req.SetBasicAuth(c.user, c.password)
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("reach the log server: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return errors.New("log server refused the login")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("log server answered %d", resp.StatusCode)
	}
	body := http.MaxBytesReader(nil, resp.Body, maxReplyBytes)
	if err := read(body); err != nil {
		// A line cut at the cap fails to decode first, so the reader's own sticky error is checked too.
		_, readErr := body.Read(nil)
		if _, ok := errors.AsType[*http.MaxBytesError](errors.Join(err, readErr)); ok {
			return errors.New("log server reply too large; narrow the search")
		}
		return err
	}
	return nil
}
