// Package notify sends the session alerts to ntfy (https://ntfy.sh).
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/session"
)

// ntfy allows at most three action buttons.
const maxActions = 3

var priorities = map[string]int{"min": 1, "low": 2, "default": 3, "high": 4, "urgent": 5}

var tags = map[string][]string{
	session.KindStart:  {"arrow_forward"},
	session.KindStage:  {"thermometer"},
	session.KindAlert:  {"warning"},
	session.KindInfo:   {"bell"},
	session.KindReturn: {"ok"},
	session.KindWait:   {"hourglass_flowing_sand"},
	session.KindDone:   {"white_check_mark"},
	session.KindStop:   {"stop_sign"},
	session.KindSensor: {"rotating_light"},
}

// Notifier publishes the log entries marked for notification.
type Notifier struct {
	server string
	topic  string
	token  string
	webURL string
	client *http.Client
	log    *slog.Logger
	// Backoff is the delay before each retry of a failed publish.
	Backoff []time.Duration
}

// New returns a notifier for the topic URL (e.g. https://ntfy.sh/mytopic).
// The web URL is the address of the web app on the Pi, used for the links
// and the action buttons.
func New(topicURL, token, webURL string, log *slog.Logger) (*Notifier, error) {
	u, err := url.Parse(topicURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid ntfy URL %q", topicURL)
	}

	path := strings.Trim(u.Path, "/")

	i := strings.LastIndex(path, "/")
	topic := path[i+1:]

	if topic == "" {
		return nil, fmt.Errorf("the ntfy URL %q has no topic", topicURL)
	}

	u.Path, u.RawQuery = "/"+path[:max(i, 0)], ""

	return &Notifier{
		server:  strings.TrimSuffix(u.String(), "/"),
		topic:   topic,
		token:   token,
		webURL:  strings.TrimSuffix(webURL, "/"),
		client:  &http.Client{Timeout: 15 * time.Second},
		log:     log,
		Backoff: []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second},
	}, nil
}

// Run sends the notifications until the context is cancelled.
func (n *Notifier) Run(ctx context.Context, bus *events.Bus) {
	ch, cancel := bus.Subscribe(64)
	defer cancel()

	n.log.Info("sending notifications", "server", n.server, "topic", n.topic)

	for {
		select {
		case <-ctx.Done():
			return
		case e := <-ch:
			note, ok := e.Data.(session.Note)
			if !ok || e.Type != events.TypeLog || !note.Notify {
				continue
			}

			if err := n.sendRetry(ctx, note); err != nil {
				n.log.Error("cannot send the notification", "error", err, "message", note.Message)
			}
		}
	}
}

func (n *Notifier) sendRetry(ctx context.Context, note session.Note) error {
	err := n.Send(ctx, note)

	for _, d := range n.Backoff {
		if err == nil || ctx.Err() != nil {
			break
		}

		n.log.Warn("cannot send the notification, retrying", "error", err, "in", d)

		select {
		case <-ctx.Done():
		case <-time.After(d):
			err = n.Send(ctx, note)
		}
	}

	return err
}

type action struct {
	Action string `json:"action"`
	Label  string `json:"label"`
	URL    string `json:"url"`
	Method string `json:"method,omitempty"`
	Clear  bool   `json:"clear,omitempty"`
}

type message struct {
	Topic    string   `json:"topic"`
	Title    string   `json:"title"`
	Message  string   `json:"message"`
	Priority int      `json:"priority"`
	Tags     []string `json:"tags,omitempty"`
	Click    string   `json:"click,omitempty"`
	Actions  []action `json:"actions,omitempty"`
}

// Message builds the ntfy message of the note.
func (n *Notifier) Message(note session.Note) any {
	m := message{
		Topic:    n.topic,
		Title:    note.Title,
		Message:  note.Message,
		Priority: priorities[note.Priority],
		Tags:     tags[note.Kind],
	}

	if m.Priority == 0 {
		m.Priority = priorities["default"]
	}

	if n.webURL == "" {
		return m
	}

	m.Click = n.webURL + "/"
	m.Actions = []action{{Action: "view", Label: "Open", URL: m.Click}}
	api := n.webURL + "/api/v2/session"

	if note.Advance {
		m.Actions = append(m.Actions, action{Action: "http", Label: "Next stage", URL: api + "/advance", Method: http.MethodPost, Clear: true})
	}

	if note.Ack {
		m.Actions = append(m.Actions, action{Action: "http", Label: "Acknowledge", URL: api + "/ack", Method: http.MethodPost, Clear: true})
	}

	if note.Active && len(m.Actions) < maxActions {
		m.Actions = append(m.Actions, action{Action: "http", Label: "Stop", URL: api, Method: http.MethodDelete, Clear: true})
	}

	return m
}

// Send publishes the note once.
func (n *Notifier) Send(ctx context.Context, note session.Note) error {
	body, err := json.Marshal(n.Message(note))
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.server, bytes.NewReader(body))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")

	if n.token != "" {
		req.Header.Set("Authorization", "Bearer "+n.token)
	}

	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return errors.New(resp.Status + ": " + strings.TrimSpace(string(msg)))
	}

	return nil
}
