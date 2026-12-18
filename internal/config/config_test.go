package config_test

import (
	"errors"
	"flag"
	"io"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/config"
)

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

// defaults returns the default configuration changed by fn.
func defaults(fn func(*config.Config)) config.Config {
	c := config.Config{
		Addr:     "0.0.0.0:8000",
		Root:     "/sys/bus/w1/devices",
		Interval: time.Second,
		Profiles: "/etc/tempreader/profiles",
		StateDir: "/var/lib/tempreader",
		Ambient:  21,
	}

	if fn != nil {
		fn(&c)
	}

	return c
}

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want config.Config
	}{
		{
			name: "defaults",
			want: defaults(nil),
		},
		{
			name: "env",
			env: map[string]string{
				"TEMPREADER_ADDR": ":9000", "TEMPREADER_ROOT": "/tmp/w1", "TEMPREADER_DEBUG": "yes",
				"TEMPREADER_AMBIENT": "18.5", "TEMPREADER_INTERVAL": "2s", "STATE_DIRECTORY": "/run/state",
				"TEMPREADER_NTFY_URL": "https://ntfy.sh/t", "TEMPREADER_NTFY_TOKEN": "tk_secret",
			},
			want: defaults(func(c *config.Config) {
				c.Addr, c.Root, c.Debug, c.Ambient, c.Interval = ":9000", "/tmp/w1", true, 18.5, 2*time.Second
				c.StateDir, c.NtfyURL, c.NtfyToken = "/run/state", "https://ntfy.sh/t", "tk_secret"
			}),
		},
		{
			name: "flags override env",
			args: []string{"-addr", ":7000", "-debug=false", "-version", "-ambient", "15", "-state", "/data"},
			env:  map[string]string{"TEMPREADER_ADDR": ":9000", "TEMPREADER_DEBUG": "true", "TEMPREADER_STATE": "/x"},
			want: defaults(func(c *config.Config) {
				c.Addr, c.Version, c.Ambient, c.StateDir = ":7000", true, 15, "/data"
			}),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := config.Parse(tt.args, env(tt.env), io.Discard)
			if err != nil {
				t.Fatal(err)
			}

			if got != tt.want {
				t.Errorf("Parse() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := config.Parse([]string{"-help"}, env(nil), io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("Parse(-help) error = %v, want flag.ErrHelp", err)
	}

	if _, err := config.Parse(nil, env(map[string]string{"TEMPREADER_DEBUG": "maybe"}), io.Discard); err == nil {
		t.Error("Parse() with invalid boolean expected an error")
	}

	if _, err := config.Parse(nil, env(map[string]string{"TEMPREADER_AMBIENT": "warm"}), io.Discard); err == nil {
		t.Error("Parse() with invalid ambient expected an error")
	}

	if _, err := config.Parse([]string{"-interval", "1ms"}, env(nil), io.Discard); err == nil {
		t.Error("Parse() with a too short interval expected an error")
	}

	if _, err := config.Parse([]string{"extra"}, env(nil), io.Discard); err == nil {
		t.Error("Parse() with extra arguments expected an error")
	}
}
