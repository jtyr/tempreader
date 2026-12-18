package api_test

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/api"
	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/profile"
	"github.com/jtyr/tempreader/v2/internal/sampler"
	"github.com/jtyr/tempreader/v2/internal/sensor"
	"github.com/jtyr/tempreader/v2/internal/sensortest"
	"github.com/jtyr/tempreader/v2/internal/session"
)

func newSessionServer(t *testing.T) (*httptest.Server, *session.Manager, *events.Bus) {
	t.Helper()

	root := sensortest.Dir(t)
	sensortest.SetTemperature(t, root, "28-0116213c40ee", 23187)

	profiles := t.TempDir()
	if err := os.WriteFile(filepath.Join(profiles, "tea.yaml"),
		[]byte("name: Tea\nstages:\n  - name: Steep\n    type: timer\n    duration: 3m\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := events.New()
	smp := sampler.New(sensor.New(root), time.Second, bus, log)
	smp.Poll(context.Background())

	store := &profile.Store{Dir: profiles}
	mgr := session.NewManager(session.Config{StateDir: t.TempDir(), Ambient: 21}, smp, store, bus, log)

	srv := httptest.NewServer(api.New(smp, api.Options{Profiles: store, Sessions: mgr, Bus: bus}, log))
	t.Cleanup(srv.Close)

	return srv, mgr, bus
}

func do(t *testing.T, method, url, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b)
}

func TestSessionRoutes(t *testing.T) {
	srv, _, _ := newSessionServer(t)
	u := srv.URL + "/api/v2"

	for _, tc := range []struct {
		method, path, body string
		status             int
		contains           string
	}{
		{"GET", "/profiles", "", 200, `"profiles":[{"id":"tea","name":"Tea","stages":1}]`},
		{"GET", "/profiles/tea", "", 200, `"duration":"3m0s"`},
		{"GET", "/profiles/nope", "", 404, "profile not found"},
		{"GET", "/session", "", 404, "no session"},
		{"POST", "/session/ack", "", 404, "no session"},
		{"POST", "/session", `{"bogus":1}`, 400, "invalid request body"},
		{"POST", "/session", `{}`, 400, "either a profile or a threshold"},
		{"POST", "/session", `{"profile":"tea"}`, 201, `"status":"running"`},
		{"POST", "/session", `{"threshold":40}`, 409, "already running"},
		{"GET", "/session", "", 200, `"temp":23.187`},
		{"GET", "/session/history", "", 200, `"points":[[`},
		{"POST", "/session/ack", "", 200, `"needsAck":false`},
		{"POST", "/session/advance", "", 200, `"status":"finished"`},
		{"DELETE", "/session", "", 409, "not running"},
		{"OPTIONS", "/session", "", 204, ""},
	} {
		status, body := do(t, tc.method, u+tc.path, tc.body)
		if status != tc.status || !strings.Contains(body, tc.contains) {
			t.Errorf("%s %s: %d %s, want %d with %q", tc.method, tc.path, status, body, tc.status, tc.contains)
		}
	}
}

func TestEvents(t *testing.T) {
	srv, mgr, _ := newSessionServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v2/events", nil)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("content type = %q", ct)
	}

	lines := bufio.NewScanner(resp.Body)
	next := func(prefix string) string {
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), prefix) {
				return lines.Text()
			}
		}

		t.Fatalf("no %q line: %v", prefix, lines.Err())

		return ""
	}

	// The current state (no session) comes first.
	if l := next("event:"); l != "event: state" {
		t.Errorf("first event = %q", l)
	}

	if l := next("data:"); l != "data: null" {
		t.Errorf("first data = %q", l)
	}

	if _, err := mgr.Start(session.StartRequest{Profile: "tea"}); err != nil {
		t.Fatal(err)
	}

	next("event: log")

	if l := next("data:"); !strings.Contains(l, "Started Tea") {
		t.Errorf("data = %q", l)
	}
}
