// Package config parses the command line flags and the TEMPREADER_*
// environment variables.
package config

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/jtyr/tempreader/v2/internal/sensor"
)

// Config holds the runtime configuration.
type Config struct {
	// Addr is the port or ip:port for the HTTP server.
	Addr string
	// Root is the directory with the 1-Wire devices.
	Root string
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

	return c, nil
}

func envString(lookupEnv func(string) (string, bool), key, fallback string) string {
	if v, ok := lookupEnv(key); ok {
		return v
	}

	return fallback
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
