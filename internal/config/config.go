// Package config parses the command line flags and the TEMPREADER_*
// environment variables.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jtyr/tempreader/v2/internal/sensor"
)

// Config holds the runtime configuration.
type Config struct {
	// Addr is the port or ip:port for the HTTP server.
	Addr string
	// Root is the directory with the 1-Wire devices.
	Root string
	// Sensor is the sensor used by the sessions (the first one if empty).
	Sensor string
	// Interval is how often the sensors are read.
	Interval time.Duration
	// Profiles is the directory with the profiles.
	Profiles string
	// StateDir is the directory for the session state and history.
	StateDir string
	// Ambient is the ambient temperature for the cooling estimates.
	Ambient float64
	// URL is the address of the web app used in the notifications.
	URL string
	// NtfyURL is the ntfy topic URL. Notifications are disabled if empty.
	NtfyURL string
	// NtfyToken is the ntfy access token.
	NtfyToken string
	// Debug enables verbose logging.
	Debug bool
	// Version requests printing the version and exiting.
	Version bool
}

// Parse parses the arguments (without the program name). Environment
// variables provide the defaults and flags override them. It returns
// flag.ErrHelp when the help was requested.
func Parse(args []string, lookupEnv func(string) (string, bool), out io.Writer) (Config, error) {
	var c Config

	fs := flag.NewFlagSet("tempreader", flag.ContinueOnError)
	fs.SetOutput(out)

	fs.StringVar(&c.Addr, "addr", envString(lookupEnv, "TEMPREADER_ADDR", "0.0.0.0:8000"),
		"port or ip:port for the HTTP server (env TEMPREADER_ADDR)")
	fs.StringVar(&c.Root, "root", envString(lookupEnv, "TEMPREADER_ROOT", sensor.DefaultRoot),
		"directory with the 1-Wire devices (env TEMPREADER_ROOT)")

	fs.StringVar(&c.Sensor, "sensor", envString(lookupEnv, "TEMPREADER_SENSOR", ""),
		"sensor used by the sessions, the first one if empty (env TEMPREADER_SENSOR)")

	interval, err := envDuration(lookupEnv, "TEMPREADER_INTERVAL", time.Second)
	if err != nil {
		return c, err
	}

	fs.DurationVar(&c.Interval, "interval", interval, "how often the sensors are read (env TEMPREADER_INTERVAL)")
	fs.StringVar(&c.Profiles, "profiles", envString(lookupEnv, "TEMPREADER_PROFILES", "/etc/tempreader/profiles"),
		"directory with the profiles (env TEMPREADER_PROFILES)")

	// systemd sets STATE_DIRECTORY for the StateDirectory= of the unit.
	fs.StringVar(&c.StateDir, "state", envString(lookupEnv, "TEMPREADER_STATE",
		envString(lookupEnv, "STATE_DIRECTORY", "/var/lib/tempreader")),
		"directory for the session state and history (env TEMPREADER_STATE)")

	ambient, err := envFloat(lookupEnv, "TEMPREADER_AMBIENT", 21)
	if err != nil {
		return c, err
	}

	fs.Float64Var(&c.Ambient, "ambient", ambient,
		"ambient temperature in °C for the first cooling estimates (env TEMPREADER_AMBIENT)")
	fs.StringVar(&c.URL, "url", envString(lookupEnv, "TEMPREADER_URL", ""),
		"address of the web app used in the notifications, http://<hostname>:<port> if empty (env TEMPREADER_URL)")
	fs.StringVar(&c.NtfyURL, "ntfy-url", envString(lookupEnv, "TEMPREADER_NTFY_URL", ""),
		"ntfy topic URL, notifications are disabled if empty (env TEMPREADER_NTFY_URL)")

	// The token is read only from the environment to keep it out of the
	// process list.
	c.NtfyToken = envString(lookupEnv, "TEMPREADER_NTFY_TOKEN", "")

	debug, err := envBool(lookupEnv, "TEMPREADER_DEBUG", false)
	if err != nil {
		return c, err
	}

	fs.BoolVar(&c.Debug, "debug", debug, "show more verbose output (env TEMPREADER_DEBUG)")
	fs.BoolVar(&c.Version, "version", false, "show version and exit")

	if err := fs.Parse(args); err != nil {
		return c, err
	}

	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}

	if c.Interval < 100*time.Millisecond {
		return c, errors.New("the interval must be at least 100ms")
	}

	return c, nil
}

func envString(lookupEnv func(string) (string, bool), key, fallback string) string {
	if v, ok := lookupEnv(key); ok {
		return v
	}

	return fallback
}

func envDuration(lookupEnv func(string) (string, bool), key string, fallback time.Duration) (time.Duration, error) {
	v, ok := lookupEnv(key)
	if !ok || v == "" {
		return fallback, nil
	}

	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback, fmt.Errorf("invalid duration %q for %s", v, key)
	}

	return d, nil
}

func envFloat(lookupEnv func(string) (string, bool), key string, fallback float64) (float64, error) {
	v, ok := lookupEnv(key)
	if !ok || v == "" {
		return fallback, nil
	}

	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return fallback, fmt.Errorf("invalid number %q for %s", v, key)
	}

	return f, nil
}

func envBool(lookupEnv func(string) (string, bool), key string, fallback bool) (bool, error) {
	v, ok := lookupEnv(key)
	if !ok {
		return fallback, nil
	}

	switch strings.ToLower(strings.TrimSpace(v)) {
	case "yes", "y", "on":
		return true, nil
	case "no", "n", "off", "":
		return false, nil
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback, fmt.Errorf("invalid boolean value %q for %s", v, key)
	}

	return b, nil
}
