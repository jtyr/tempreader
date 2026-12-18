// Command tempreader serves the temperature of DS18B20 sensors over HTTP.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jtyr/tempreader/v2/internal/api"
	"github.com/jtyr/tempreader/v2/internal/config"
	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/notify"
	"github.com/jtyr/tempreader/v2/internal/profile"
	"github.com/jtyr/tempreader/v2/internal/sampler"
	"github.com/jtyr/tempreader/v2/internal/sensor"
	"github.com/jtyr/tempreader/v2/internal/session"
	"github.com/jtyr/tempreader/v2/internal/version"
	"github.com/jtyr/tempreader/v2/internal/web"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	cfg, err := config.Parse(args, os.LookupEnv, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}

	if cfg.Version {
		fmt.Printf("tempreader v%s\n", version.Version)
		return 0
	}

	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	bus := events.New()
	smp := sampler.New(sensor.New(cfg.Root), cfg.Interval, bus, log)
	profiles := &profile.Store{Dir: cfg.Profiles}
	logProfiles(profiles, log)

	mgr := session.NewManager(session.Config{StateDir: cfg.StateDir, Sensor: cfg.Sensor, Ambient: cfg.Ambient},
		smp, profiles, bus, log)
	if err := mgr.Load(); err != nil {
		log.Error("cannot resume the session", "error", err)
	}

	var wg sync.WaitGroup

	wg.Go(func() { smp.Run(ctx) })
	wg.Go(func() { mgr.Run(ctx) })

	if cfg.NtfyURL != "" {
		n, err := notify.New(cfg.NtfyURL, cfg.NtfyToken, webURL(cfg), log)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}

		wg.Go(func() { n.Run(ctx, bus) })
	}

	srv := &http.Server{
		Addr: cfg.Addr,
		Handler: api.New(smp, api.Options{Profiles: profiles, Sessions: mgr, Bus: bus, Web: web.Handler()},
			log),
		ReadHeaderTimeout: 10 * time.Second,
		// The event streams end when the context is cancelled.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	errCh := make(chan error, 1)

	go func() {
		log.Info("starting server", "addr", cfg.Addr, "root", cfg.Root, "version", version.Version)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		log.Error("server failed", "error", err)
		return 1
	case <-ctx.Done():
	}

	log.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown failed", "error", err)
		return 1
	}

	wg.Wait()

	return 0
}

// webURL returns the address of the web app used in the notifications.
func webURL(cfg config.Config) string {
	if cfg.URL != "" {
		return cfg.URL
	}

	_, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		port = cfg.Addr
	}

	host, err := os.Hostname()
	if err != nil {
		host = "localhost"
	}

	return "http://" + net.JoinHostPort(host, port)
}

func logProfiles(store *profile.Store, log *slog.Logger) {
	list, err := store.List()
	if err != nil {
		log.Warn("cannot list the profiles", "dir", store.Dir, "error", err)
		return
	}

	for _, p := range list {
		if p.Error != "" {
			log.Warn("invalid profile", "id", p.ID, "error", p.Error)
		} else {
			log.Info("profile", "id", p.ID, "name", p.Name)
		}
	}
}
