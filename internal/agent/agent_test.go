package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"
)

var (
	thread      = Thread{RoomID: "!room:example.org", RootID: "$root1"}
	otherThread = Thread{RoomID: "!room:example.org", RootID: "$root2"}
	sentAt      = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	errModel    = errors.New("model down")
)

type completeFunc func(ctx context.Context, entries []Entry) (Completion, error)

type turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

func encode(t turn) Entry {
	b, err := json.Marshal(t)
	if err != nil {
		panic(err) // A test helper marshalling a plain struct cannot fail.
	}
	return b
}

func lastText(entries []Entry) string {
	var last turn
	_ = json.Unmarshal(entries[len(entries)-1], &last) // Tests only build valid entries.
	return last.Text
}

func echo(_ context.Context, entries []Entry) (Completion, error) {
	text := "re: " + lastText(entries)
	return Completion{Entries: []Entry{encode(turn{Role: "assistant", Text: text})}, Text: text}, nil
}

func fail(context.Context, []Entry) (Completion, error) { return Completion{}, errModel }

// holdFirst blocks the model's first call until release is closed, then returns firstErr or echoes.
func holdFirst(release <-chan struct{}, firstErr error) completeFunc {
	var once sync.Once
	return func(ctx context.Context, entries []Entry) (Completion, error) {
		first := false
		once.Do(func() { first = true })
		if !first {
			return echo(ctx, entries)
		}
		<-release
		if firstErr != nil {
			return Completion{}, firstErr
		}
		return echo(ctx, entries)
	}
}

type fakeModel struct {
	complete  completeFunc
	encodeErr error

	mu      sync.Mutex
	encoded [][]Message
	calls   []string
	sizes   []int
	tools   [][]Tool
}

// Encode joins collected texts with "|" so tests can see which messages went into one turn.
func (m *fakeModel) Encode(msgs []Message) (Entry, error) {
	m.mu.Lock()
	m.encoded = append(m.encoded, msgs)
	m.mu.Unlock()
	if m.encodeErr != nil {
		return nil, m.encodeErr
	}
	texts := make([]string, len(msgs))
	for i, msg := range msgs {
		texts[i] = msg.Text
	}
	return encode(turn{Role: "user", Text: strings.Join(texts, "|")}), nil
}

func (m *fakeModel) Complete(ctx context.Context, entries []Entry, tools []Tool) (Completion, error) {
	m.mu.Lock()
	m.calls = append(m.calls, lastText(entries))
	m.sizes = append(m.sizes, len(entries))
	m.tools = append(m.tools, tools)
	m.mu.Unlock()
	return m.complete(ctx, entries)
}

type storedMessage struct {
	msg  Message
	sent bool
}

type fakeStore struct {
	addErr    error
	loadErr   error
	appendErr error
	deleteErr error

	mu       sync.Mutex
	threads  map[Thread][]Entry
	messages map[Thread][]storedMessage
}

func (h *fakeStore) AddMessage(ctx context.Context, t Thread, m Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.addErr != nil {
		return h.addErr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.messages[t] = append(h.messages[t], storedMessage{msg: m})
	return nil
}

func (h *fakeStore) Load(_ context.Context, t Thread) ([]Entry, []Message, error) {
	if h.loadErr != nil {
		return nil, nil, h.loadErr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var unsent []Message
	for _, m := range h.messages[t] {
		if !m.sent {
			unsent = append(unsent, m.msg)
		}
	}
	return slices.Clone(h.threads[t]), unsent, nil
}

func (h *fakeStore) AddEntries(ctx context.Context, t Thread, sent []Message, entries []Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.appendErr != nil {
		return h.appendErr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.threads[t] = append(h.threads[t], entries...)
	for _, s := range sent {
		for i, m := range h.messages[t] {
			if m.msg.EventID == s.EventID {
				h.messages[t][i].sent = true
			}
		}
	}
	return nil
}

func (h *fakeStore) DeleteMessages(ctx context.Context, t Thread, msgs []Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.deleteErr != nil {
		return h.deleteErr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.messages[t] = slices.DeleteFunc(h.messages[t], func(m storedMessage) bool {
		return !m.sent && slices.ContainsFunc(msgs, func(d Message) bool { return d.EventID == m.msg.EventID })
	})
	return nil
}

type env struct {
	agent *Agent
	model *fakeModel
	store *fakeStore

	mu       sync.Mutex
	events   int
	sent     []string
	sendErr  error
	sendHang bool
}

func setup(complete completeFunc) *env {
	e := &env{
		model: &fakeModel{complete: complete},
		store: &fakeStore{
			threads:  map[Thread][]Entry{},
			messages: map[Thread][]storedMessage{},
		},
	}
	e.agent = New(e.model, e.store, time.Minute, nil)
	return e
}

func (e *env) answer(t *testing.T, th Thread, text string) error {
	e.mu.Lock()
	e.events++
	id := fmt.Sprintf("$event%d", e.events)
	e.mu.Unlock()
	return e.agent.Answer(t.Context(), th, Message{EventID: id, Sender: "alice", Text: text, Sent: sentAt}, e.send)
}

func (e *env) send(ctx context.Context, text string) error {
	if e.sendHang {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sent = append(e.sent, text)
	return e.sendErr
}

func (e *env) check(t *testing.T, wantSent, wantStored, wantCalls []string) {
	t.Helper()
	e.mu.Lock()
	gotSent := slices.Clone(e.sent)
	e.mu.Unlock()
	if !slices.Equal(gotSent, wantSent) {
		t.Errorf("sent = %v, want %v", gotSent, wantSent)
	}
	gotStored := []string{}
	e.store.mu.Lock()
	for _, entry := range e.store.threads[thread] {
		var tr turn
		_ = json.Unmarshal(entry, &tr) // The fake model only encodes valid entries.
		gotStored = append(gotStored, tr.Role+":"+tr.Text)
	}
	e.store.mu.Unlock()
	if !slices.Equal(gotStored, wantStored) {
		t.Errorf("history = %v, want %v", gotStored, wantStored)
	}
	e.model.mu.Lock()
	gotCalls := slices.Clone(e.model.calls)
	e.model.mu.Unlock()
	if wantCalls != nil && !slices.Equal(gotCalls, wantCalls) {
		t.Errorf("model calls = %v, want %v", gotCalls, wantCalls)
	}
}

func TestAnswerOneTurn(t *testing.T) {
	t.Parallel()
	errSend := errors.New("room gone")
	stored := []string{"user:hi", "assistant:re: hi"}
	hi, none := []string{"hi"}, []string{}
	tests := []struct {
		name       string
		complete   completeFunc
		encodeErr  error
		addErr     error
		loadErr    error
		appendErr  error
		sendErr    error
		sendHang   bool
		wantErr    bool
		wantSent   []string
		wantStored []string
		wantCalls  []string
	}{
		{name: "answers", complete: echo, wantSent: []string{"re: hi"}, wantStored: stored, wantCalls: hi},
		{
			name: "stores a completion arriving at the deadline",
			complete: func(ctx context.Context, entries []Entry) (Completion, error) {
				<-ctx.Done()
				return echo(ctx, entries)
			},
			wantSent:   []string{"re: hi"},
			wantStored: stored,
			wantCalls:  hi,
		},
		{name: "send fails", complete: echo, sendErr: errSend, wantErr: true, wantSent: []string{"re: hi"}, wantStored: stored, wantCalls: hi},
		{name: "send hangs", complete: echo, sendHang: true, wantErr: true, wantStored: stored, wantCalls: hi},
		{name: "complete fails", complete: fail, wantErr: true, wantCalls: hi},
		{name: "encode fails", complete: echo, encodeErr: errModel, wantErr: true, wantCalls: none},
		{name: "storing the message fails", complete: echo, addErr: errModel, wantErr: true, wantCalls: none},
		{name: "load fails", complete: echo, loadErr: errModel, wantErr: true, wantCalls: none},
		{name: "store fails", complete: echo, appendErr: errModel, wantErr: true, wantCalls: hi},
		{
			name: "completion has no text",
			complete: func(context.Context, []Entry) (Completion, error) {
				return Completion{Entries: []Entry{encode(turn{Role: "assistant"})}}, nil
			},
			wantErr:   true,
			wantCalls: hi,
		},
		{
			name: "completion has no entry",
			complete: func(context.Context, []Entry) (Completion, error) {
				return Completion{Text: "hi"}, nil
			},
			wantErr:   true,
			wantCalls: hi,
		},
		{
			name: "times out",
			complete: func(ctx context.Context, _ []Entry) (Completion, error) {
				<-ctx.Done()
				return Completion{}, ctx.Err()
			},
			wantErr:   true,
			wantCalls: hi,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := setup(tt.complete)
				e.model.encodeErr = tt.encodeErr
				e.store.addErr = tt.addErr
				e.store.loadErr = tt.loadErr
				e.store.appendErr = tt.appendErr
				e.sendErr = tt.sendErr
				e.sendHang = tt.sendHang

				err := e.answer(t, thread, "hi")

				if (err != nil) != tt.wantErr {
					t.Errorf("Answer() error = %v, want error %v", err, tt.wantErr)
				}
				e.check(t, tt.wantSent, tt.wantStored, tt.wantCalls)
				want := []Message{{EventID: "$event1", Sender: "alice", Text: "hi", Sent: sentAt}}
				if tt.loadErr == nil && tt.addErr == nil && (len(e.model.encoded) != 1 || !slices.Equal(e.model.encoded[0], want)) {
					t.Errorf("model encoded %v, want [%v]", e.model.encoded, want)
				}
			})
		})
	}
}

func TestAnswerKeepsConversation(t *testing.T) {
	t.Parallel()
	e := setup(echo)

	for _, text := range []string{"hi", "again"} {
		if err := e.answer(t, thread, text); err != nil {
			t.Fatalf("Answer(%q) error = %v", text, err)
		}
	}

	e.check(t,
		[]string{"re: hi", "re: again"},
		[]string{"user:hi", "assistant:re: hi", "user:again", "assistant:re: again"},
		[]string{"hi", "again"})
	if want := []int{1, 3}; !slices.Equal(e.model.sizes, want) {
		t.Errorf("model got %v entries per call, want %v (earlier turns included)", e.model.sizes, want)
	}
}

func TestAnswerKeepsMessagesWhileBusy(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		e := setup(holdFirst(release, nil))
		first := make(chan error, 1)
		go func() { first <- e.answer(t, thread, "a") }()
		synctest.Wait()

		for _, text := range []string{"b", "c"} {
			if err := e.answer(t, thread, text); !errors.Is(err, ErrBusy) {
				t.Fatalf("Answer(%q) while busy error = %v, want %v", text, err, ErrBusy)
			}
		}
		close(release)
		if err := <-first; err != nil {
			t.Fatalf("Answer() error = %v", err)
		}
		if err := e.answer(t, thread, "d"); err != nil {
			t.Fatalf("Answer() after the turn error = %v", err)
		}

		e.check(t,
			[]string{"re: a", "re: b|c|d"},
			[]string{"user:a", "assistant:re: a", "user:b|c|d", "assistant:re: b|c|d"},
			[]string{"a", "b|c|d"})
	})
}

func TestAnswerKeepsMessagesOfFailedTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		e := setup(holdFirst(release, errModel))
		first := make(chan error, 1)
		go func() { first <- e.answer(t, thread, "a") }()
		synctest.Wait()

		if err := e.answer(t, thread, "b"); !errors.Is(err, ErrBusy) {
			t.Fatalf("Answer() while busy error = %v, want %v", err, ErrBusy)
		}
		close(release)
		if err := <-first; !errors.Is(err, errModel) {
			t.Fatalf("Answer() error = %v, want %v", err, errModel)
		}
		if err := e.answer(t, thread, "c"); err != nil {
			t.Fatalf("Answer() after the failure error = %v", err)
		}

		e.check(t, []string{"re: a|b|c"}, []string{"user:a|b|c", "assistant:re: a|b|c"}, []string{"a", "a|b|c"})
	})
}

func TestAnswerFreesThreadAfterPanic(t *testing.T) {
	t.Parallel()
	var once sync.Once
	e := setup(func(ctx context.Context, entries []Entry) (Completion, error) {
		once.Do(func() { panic("provider bug") })
		return echo(ctx, entries)
	})

	func() {
		defer func() {
			if r := recover(); r != "provider bug" {
				t.Errorf("recover() = %v, want the panic passed on", r)
			}
		}()
		_ = e.answer(t, thread, "a")
	}()
	if err := e.answer(t, thread, "b"); err != nil {
		t.Fatalf("Answer() after a panic error = %v", err)
	}

	e.check(t, []string{"re: a|b"}, []string{"user:a|b", "assistant:re: a|b"}, []string{"a", "a|b"})
}

func TestAnswerDoesNotBlockOtherThreads(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		e := setup(holdFirst(release, nil))
		slow := make(chan error, 1)
		go func() { slow <- e.answer(t, thread, "slow") }()
		synctest.Wait()

		if err := e.answer(t, otherThread, "fast"); err != nil {
			t.Errorf("Answer() in another thread error = %v", err)
		}
		e.check(t, []string{"re: fast"}, []string{}, nil)

		close(release)
		if err := <-slow; err != nil {
			t.Errorf("Answer() slow error = %v", err)
		}
	})
}

func TestAnswerDropsMessagesThatCannotSucceed(t *testing.T) {
	t.Parallel()
	errDelete := errors.New("disk full")
	tests := []struct {
		name      string
		err       error
		deleteErr error
		wantCalls []string
	}{
		{name: "refused", err: ErrRefused, wantCalls: []string{"a", "b"}},
		{name: "cut off", err: ErrTruncated, wantCalls: []string{"a", "b"}},
		{name: "no answer", err: ErrNoAnswer, wantCalls: []string{"a", "b"}},
		{name: "too many rounds", err: ErrTooManyRounds, wantCalls: []string{"a", "b"}},
		{name: "temporary failure keeps them", err: errModel, wantCalls: []string{"a", "a|b"}},
		{name: "delete fails", err: ErrRefused, deleteErr: errDelete, wantCalls: []string{"a", "a|b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var once sync.Once
			e := setup(func(ctx context.Context, entries []Entry) (Completion, error) {
				var err error
				once.Do(func() { err = tt.err })
				if err != nil {
					return Completion{}, err
				}
				return echo(ctx, entries)
			})
			e.store.deleteErr = tt.deleteErr

			err := e.answer(t, thread, "a")

			if !errors.Is(err, tt.err) {
				t.Errorf("Answer() error = %v, want %v", err, tt.err)
			}
			if tt.deleteErr != nil && !errors.Is(err, tt.deleteErr) {
				t.Errorf("Answer() error = %v, want it to include %v", err, tt.deleteErr)
			}
			e.store.deleteErr = nil
			if err := e.answer(t, thread, "b"); err != nil {
				t.Fatalf("Answer() after the failure error = %v", err)
			}
			last := tt.wantCalls[len(tt.wantCalls)-1]
			e.check(t, []string{"re: " + last}, []string{"user:" + last, "assistant:re: " + last}, tt.wantCalls)
		})
	}
}

func TestAnswerSendsReplyWhenShutdownStarts(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	e := setup(func(c context.Context, entries []Entry) (Completion, error) {
		cancel()
		return echo(c, entries)
	})

	send := func(c context.Context, text string) error {
		if _, ok := c.Deadline(); !ok {
			t.Error("send ctx has no deadline")
		}
		return e.send(c, text)
	}

	err := e.agent.Answer(ctx, thread, Message{EventID: "$event1", Sender: "alice", Text: "hi", Sent: sentAt}, send)
	if err != nil {
		t.Fatalf("Answer() error = %v", err)
	}

	e.check(t, []string{"re: hi"}, []string{"user:hi", "assistant:re: hi"}, nil)
}

type fakeTool struct {
	name string
	out  string
	err  error
}

func (f fakeTool) Name() string            { return f.name }
func (f fakeTool) Description() string     { return "test tool" }
func (f fakeTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f fakeTool) Run(context.Context, json.RawMessage) (string, error) {
	return f.out, f.err
}

func TestAnswerGivesToolsOfTheRoom(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		thread Thread
		want   []string
	}{
		{name: "room with tools", thread: Thread{RoomID: "!dev:example.org", RootID: "$root"}, want: []string{"a", "b"}},
		{name: "other room with tools", thread: Thread{RoomID: "!family:example.org", RootID: "$root"}, want: []string{"a"}},
		{name: "room without tools", thread: Thread{RoomID: "!chat:example.org", RootID: "$root"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := setup(echo)
			e.agent = New(e.model, e.store, time.Minute, map[string][]Tool{
				"!dev:example.org":    {fakeTool{name: "a"}, fakeTool{name: "b"}},
				"!family:example.org": {fakeTool{name: "a"}},
			})

			if err := e.answer(t, tt.thread, "hi"); err != nil {
				t.Fatalf("Answer() error = %v", err)
			}

			var names []string
			for _, tool := range e.model.tools[0] {
				names = append(names, tool.Name())
			}
			if !slices.Equal(names, tt.want) {
				t.Errorf("tools = %v, want %v", names, tt.want)
			}
		})
	}
}

func TestAnswerStoresWholeTurn(t *testing.T) {
	t.Parallel()
	e := setup(func(context.Context, []Entry) (Completion, error) {
		return Completion{
			Entries: []Entry{
				encode(turn{Role: "assistant", Text: "call"}),
				encode(turn{Role: "user", Text: "result"}),
				encode(turn{Role: "assistant", Text: "done"}),
			},
			Text: "done",
		}, nil
	})

	if err := e.answer(t, thread, "hi"); err != nil {
		t.Fatalf("Answer() error = %v", err)
	}

	e.check(t, []string{"done"}, []string{"user:hi", "assistant:call", "user:result", "assistant:done"}, nil)
}

func TestToolOutputIsCapped(t *testing.T) {
	t.Parallel()
	keep := maxToolOutput - len(truncatedNote)
	tests := []struct {
		name string
		out  string
		want string
	}{
		{name: "at the limit", out: strings.Repeat("a", maxToolOutput), want: strings.Repeat("a", maxToolOutput)},
		{name: "over the limit", out: strings.Repeat("a", maxToolOutput+1), want: strings.Repeat("a", keep) + truncatedNote},
		{
			name: "cut inside a character",
			out:  strings.Repeat("a", keep-1) + "ä" + strings.Repeat("a", maxToolOutput),
			want: strings.Repeat("a", keep-1) + truncatedNote,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := cappedTool{fakeTool{name: "big", out: tt.out}}.Run(t.Context(), nil)

			if err != nil || got != tt.want {
				t.Errorf("Run() = %d bytes ending %q, %v; want %d bytes ending %q", len(got), got[max(0, len(got)-20):], err, len(tt.want), tt.want[max(0, len(tt.want)-20):])
			}
		})
	}
}

func TestToolErrorPassesThroughCap(t *testing.T) {
	t.Parallel()
	errTool := errors.New("not found")
	if _, err := (cappedTool{fakeTool{name: "x", err: errTool}}).Run(t.Context(), nil); !errors.Is(err, errTool) {
		t.Errorf("Run() error = %v, want %v", err, errTool)
	}
}

func TestToolErrorIsCapped(t *testing.T) {
	t.Parallel()
	_, err := cappedTool{fakeTool{name: "x", err: errors.New(strings.Repeat("e", maxToolOutput+1))}}.Run(t.Context(), nil)

	if want := strings.Repeat("e", maxToolOutput-len(truncatedNote)) + truncatedNote; err == nil || err.Error() != want {
		t.Errorf("Run() error is %d bytes, want %d", len(fmt.Sprint(err)), len(want))
	}
}

func TestToolRunIsLogged(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		tool      fakeTool
		wantLevel string
		wantErr   string
	}{
		{name: "success", tool: fakeTool{name: "read_file", out: "abc"}, wantLevel: "info"},
		{name: "failure", tool: fakeTool{name: "read_file", err: errors.New("not found")}, wantLevel: "warn", wantErr: "not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			ctx := zerolog.New(&buf).WithContext(t.Context())
			_, _ = cappedTool{tt.tool}.Run(ctx, json.RawMessage(`{"secret":"user data"}`)) // The log is what this test checks.

			var got struct {
				Level       string   `json:"level"`
				Message     string   `json:"message"`
				Tool        string   `json:"tool"`
				OutputBytes int      `json:"output_bytes"`
				Error       string   `json:"error"`
				Duration    *float64 `json:"duration"`
			}
			if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
				t.Fatalf("log %q: %v", buf.String(), err)
			}
			if got.Level != tt.wantLevel || got.Message != "tool ran" || got.Tool != "read_file" || got.Error != tt.wantErr || got.Duration == nil {
				t.Errorf("log = %s", buf.String())
			}
			if got.OutputBytes != len(tt.tool.out) {
				t.Errorf("output_bytes = %d, want %d", got.OutputBytes, len(tt.tool.out))
			}
			if strings.Contains(buf.String(), "user data") {
				t.Error("log contains the tool input")
			}
		})
	}
}

func TestAnswerAfterTimeout(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		shutdown  bool
		wantErr   error
		wantCalls []string
	}{
		{name: "turn timeout drops the messages", wantErr: ErrNoAnswer, wantCalls: []string{"a", "b"}},
		{name: "shutdown keeps them", shutdown: true, wantErr: context.Canceled, wantCalls: []string{"a", "a|b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var once sync.Once
				e := setup(func(c context.Context, entries []Entry) (Completion, error) {
					first := false
					once.Do(func() { first = true })
					if !first {
						return echo(c, entries)
					}
					if tt.shutdown {
						cancel()
					}
					<-c.Done()
					return Completion{}, c.Err()
				})

				err := e.agent.Answer(ctx, thread, Message{EventID: "$event1", Sender: "alice", Text: "a", Sent: sentAt}, e.send)

				if !errors.Is(err, tt.wantErr) {
					t.Errorf("Answer() error = %v, want %v", err, tt.wantErr)
				}
				if err := e.agent.Answer(t.Context(), thread, Message{EventID: "$event2", Sender: "alice", Text: "b", Sent: sentAt}, e.send); err != nil {
					t.Fatalf("Answer() after the timeout error = %v", err)
				}
				last := tt.wantCalls[1]
				e.check(t, []string{"re: " + last}, []string{"user:" + last, "assistant:re: " + last}, tt.wantCalls)
			})
		})
	}
}
