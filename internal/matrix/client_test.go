package matrix

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"
)

const syncWithMessage = `{"next_batch":"s1","rooms":{"join":{"!room:example.org":{"timeline":{"events":[
	{"type":"m.room.message","event_id":"$msg","sender":"@alice:example.org","origin_server_ts":1,
	 "content":{"msgtype":"m.text","body":"hi"}}]}}}}}`

type blockingHandler struct {
	replyHandler
	called atomic.Bool
}

func (h *blockingHandler) HandleEvent(ctx context.Context, _ Replier, _ Event) {
	h.called.Store(true)
	<-ctx.Done()
}

func TestRunStopsHandlersWhenSyncFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var syncs atomic.Int32
		srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/filter"):
				_, _ = w.Write([]byte(`{"filter_id":"1"}`))
			case strings.HasSuffix(r.URL.Path, "/sync") && syncs.Add(1) == 1:
				_, _ = w.Write([]byte(syncWithMessage))
			default:
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"errcode":"M_UNKNOWN_TOKEN","error":"logged out"}`))
			}
		}))
		// Client sets srv.URL.
		httpClient := srv.Client()
		cli, err := mautrix.NewClient(srv.URL, bot, "token")
		if err != nil {
			t.Fatal(err)
		}
		cli.Client = httpClient
		cli.StateStore = mautrix.NewMemoryStateStore()
		h := &blockingHandler{}
		d := &dispatcher{cli: cli, h: h, log: zerolog.Nop(), typing: newTypingNotices(nil, zerolog.Nop()), joined: map[id.RoomID]time.Time{}}
		d.listen(cli.Syncer.(*mautrix.DefaultSyncer))

		err = (&Client{cli: cli, d: d}).Run(t.Context())

		if !errors.Is(err, mautrix.MUnknownToken) {
			t.Errorf("Run() error = %v, want %v", err, mautrix.MUnknownToken)
		}
		if !h.called.Load() {
			t.Error("handler never ran")
		}
	})
}
