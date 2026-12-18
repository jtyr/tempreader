package api_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/api"
	"github.com/jtyr/tempreader/v2/internal/sensor"
	"github.com/jtyr/tempreader/v2/internal/sensortest"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	root := sensortest.Dir(t)
	sensortest.SetTemperature(t, root, "28-0116213c40ee", 23187)
	sensortest.SetAttr(t, root, "28-0116213c40ee", "resolution", "12")
	sensortest.SetAttr(t, root, "28-0116213c40ee", "ext_power", "1")
	sensortest.SetW1Slave(t, root, "28-03168bf4edff", 25335, true)
	sensortest.SetW1Slave(t, root, "28-000005e2fdc3", 24750, false)

	r := sensor.New(root)
	r.RetryDelay = time.Millisecond

	srv := httptest.NewServer(api.New(r, api.Options{}, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(srv.Close)

	return srv
}

func TestRoutes(t *testing.T) {
	srv := newServer(t)

	tests := []struct {
		path   string
		status int
		body   string
	}{
		{"/tempreader/api/v1.0/sensors", 200, `{"sensors":["28-000005e2fdc3","28-0116213c40ee","28-03168bf4edff"]}`},
		{"/tempreader/api/v1.0/sensors/", 200, `{"sensors":["28-000005e2fdc3","28-0116213c40ee","28-03168bf4edff"]}`},
		{"/tempreader/api/v1.0/sensors/28-03168bf4edff", 200, `{"crc":true,"temp":25.335}`},
		{"/tempreader/api/v1.0/sensors/28-0116213c40ee/", 200, `{"crc":true,"temp":23.187}`},
		{"/tempreader/api/v1.0/sensors/28-000005e2fdc3", 503, `{"error":"sensor data failed the CRC check"}`},
		{"/tempreader/api/v1.0/sensors/28-ffffffffffff", 404, `{"error":"sensor not found"}`},
		{"/tempreader/api/v1.0/sensors/nonsense", 400, `{"error":"invalid sensor ID"}`},
		{"/api/v2/info", 200, `{"version":"dev"}`},
		{"/api/v2/sensors/28-ffffffffffff", 404, `{"error":"sensor not found"}`},
		{"/nope", 404, ""},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			status, body := get(t, srv.URL+tt.path)
			if status != tt.status {
				t.Errorf("status = %d, want %d", status, tt.status)
			}

			if tt.body != "" && strings.TrimSpace(body) != tt.body {
				t.Errorf("body = %s, want %s", body, tt.body)
			}
		})
	}
}

func TestV2Sensors(t *testing.T) {
	srv := newServer(t)

	_, body := get(t, srv.URL+"/api/v2/sensors")

	var got struct {
		Sensors []struct {
			ID    string   `json:"id"`
			Type  string   `json:"type"`
			Temp  *float64 `json:"temp"`
			Error string   `json:"error"`
		} `json:"sensors"`
	}

	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}

	if len(got.Sensors) != 3 {
		t.Fatalf("got %d sensors, want 3", len(got.Sensors))
	}

	if s := got.Sensors[0]; s.Error == "" || s.Temp != nil || s.Type != "DS18B20" {
		t.Errorf("sensor with bad CRC = %+v, want an error", s)
	}

	if s := got.Sensors[1]; s.Temp == nil || *s.Temp != 23.187 || s.Type != "DS18B20" {
		t.Errorf("sensor = %+v, want temp 23.187", s)
	}

	_, body = get(t, srv.URL+"/api/v2/sensors/28-0116213c40ee")

	var one struct {
		ID   string    `json:"id"`
		Temp float64   `json:"temp"`
		Time time.Time `json:"time"`
		sensor.Info
	}
	if err := json.Unmarshal([]byte(body), &one); err != nil {
		t.Fatal(err)
	}

	want := sensor.Info{Type: "DS18B20", Interface: "1-Wire", Range: [2]float64{-55, 125}, Accuracy: 0.5, Resolution: 0.0625, Power: "external"}
	if one.ID != "28-0116213c40ee" || one.Temp != 23.187 || one.Time.IsZero() || one.Info != want {
		t.Errorf("sensor = %s", body)
	}

	if !strings.HasPrefix(body, `{"id":"28-0116213c40ee","type":"DS18B20","interface":"1-Wire","range":[-55,125],"accuracy":0.5,"resolution":0.0625,"power":"external","temp":23.187,`) {
		t.Errorf("unexpected field order: %s", body)
	}
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(b)
}
