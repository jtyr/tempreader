package notify_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/notify"
	"github.com/jtyr/tempreader/v2/internal/session"
)

type sent struct {
	Topic    string `json:"topic"`
	Title    string `json:"title"`
	Message  string `json:"message"`
	Priority int    `json:"priority"`
	Click    string `json:"click"`
	Actions  []struct {
		Action string `json:"action"`
		Label  string `json:"label"`
		URL    string `json:"url"`
		Method string `json:"method"`
	} `json:"actions"`
}

func TestRun(t *testing.T) {
	got := make(chan sent, 4)
	fails := 1

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}

		if fails > 0 {
			fails--
			http.Error(w, "busy", http.StatusServiceUnavailable)

			return
		}

		var m sent
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Error(err)
		}

		got <- m
	}))
	defer srv.Close()

	n, err := notify.New(srv.URL+"/tempreader", "secret", "http://raspberrypi:8000/", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}

	n.Backoff = []time.Duration{time.Millisecond}

	bus := events.New()
	ctx, cancel := context.WithCancel(context.Background())

	defer cancel()

	go n.Run(ctx, bus)

	// Wait for the subscription.
	time.Sleep(50 * time.Millisecond)

	bus.Publish(events.Event{Type: events.TypeLog, Data: session.Note{
		LogEntry: session.LogEntry{Kind: session.KindStart, Message: "quiet", Notify: false},
	}})
	bus.Publish(events.Event{Type: events.TypeLog, Data: session.Note{
		LogEntry: session.LogEntry{Kind: session.KindAlert, Message: "Too cold.", Priority: "high", Notify: true, Ack: true},
		Title:    "Yoghurt · Hold",
		Active:   true,
	}})

	select {
	case m := <-got:
		if m.Topic != "tempreader" || m.Title != "Yoghurt · Hold" || m.Message != "Too cold." || m.Priority != 4 {
			t.Errorf("message = %+v", m)
		}

		if m.Click != "http://raspberrypi:8000/" || len(m.Actions) != 3 {
			t.Fatalf("click = %q, actions = %+v", m.Click, m.Actions)
		}

		if a := m.Actions[1]; a.Label != "Acknowledge" || a.URL != "http://raspberrypi:8000/api/v2/session/ack" || a.Method != http.MethodPost {
			t.Errorf("acknowledge action = %+v", a)
		}

		if a := m.Actions[2]; a.Label != "Stop" || a.Method != http.MethodDelete {
			t.Errorf("stop action = %+v", a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no notification")
	}

	select {
	case m := <-got:
		t.Errorf("unexpected notification %+v", m)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestNewInvalid(t *testing.T) {
	for _, u := range []string{"", "ntfy.sh/topic", "https://ntfy.sh/"} {
		if _, err := notify.New(u, "", "", slog.Default()); err == nil {
			t.Errorf("New(%q) succeeded", u)
		}
	}
}
