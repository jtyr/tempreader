package config_test

import (
	"errors"
	"flag"
	"io"
	"testing"

	"github.com/jtyr/tempreader/v2/internal/config"
)

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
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
			want: config.Config{Addr: "0.0.0.0:8000", Root: "/sys/bus/w1/devices"},
		},
		{
			name: "env",
			env:  map[string]string{"TEMPREADER_ADDR": ":9000", "TEMPREADER_ROOT": "/tmp/w1", "TEMPREADER_DEBUG": "yes"},
			want: config.Config{Addr: ":9000", Root: "/tmp/w1", Debug: true},
		},
		{
			name: "flags override env",
			args: []string{"-addr", ":7000", "-debug=false", "-version"},
			env:  map[string]string{"TEMPREADER_ADDR": ":9000", "TEMPREADER_DEBUG": "true"},
			want: config.Config{Addr: ":7000", Root: "/sys/bus/w1/devices", Version: true},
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

	if _, err := config.Parse([]string{"extra"}, env(nil), io.Discard); err == nil {
		t.Error("Parse() with extra arguments expected an error")
	}
}
