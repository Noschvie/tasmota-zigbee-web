// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command tasmota-zigbee-web is a web interface for the Zigbee devices of a
// Tasmota bridge.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	// The distroless image has no time zone database; embed it so TZ works.
	_ "time/tzdata"

	"github.com/noschvie/tasmota-zigbee-web/internal/clusters"
	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/config"
	"github.com/noschvie/tasmota-zigbee-web/internal/live"
	"github.com/noschvie/tasmota-zigbee-web/internal/mqtt"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/web"
)

// version is set at build time: -ldflags "-X main.version=2026.12.29".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println(version)
			return
		case "healthcheck":
			os.Exit(healthcheck())
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q (version, healthcheck)\n", os.Args[1])
			os.Exit(2)
		}
	}
	if err := run(); err != nil {
		slog.Error("stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run() error {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	cfg, err := config.FromEnvironment()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				a.Value = slog.TimeValue(a.Value.Time().In(cfg.Location))
			}
			return a
		},
	}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	hub := live.NewHub()
	// The devices can be controlled without the file, so problems with it only
	// cost the clusters after a restart.
	file, err := clusters.Open(cfg.DataDir)
	if err != nil {
		logger.Warn("clusters are lost with the next restart: check DATA_DIR and its owner", "dataDir", cfg.DataDir, "error", err.Error())
	}
	known, err := file.Load()
	if err != nil {
		logger.Error("the cluster file could not be read; probe the devices again", "error", err.Error())
	}
	store := state.New(cfg.Topics.Name(), known, hub.Publish)
	var service *commands.Service
	client := mqtt.New(cfg.MQTT, logger.With("component", "mqtt"), func(s mqtt.State) {
		problem := s.Error
		if problem == "" {
			problem = s.SubscribeError
		}
		service.ConnectionChanged(s.Phase == mqtt.Connected, problem)
	})
	service = commands.New(cfg.Topics, store, client.Publish, file.Save, commands.Timeouts{}, logger.With("component", "commands"))

	server := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: web.NewHandler(web.Dependencies{
			State: store, Commands: service, Live: hub,
			BasePath: cfg.BasePath, Version: version, Location: cfg.Location, Logger: logger.With("component", "web"),
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	logger.Warn("sign-in is disabled (AUTH_DISABLED): everyone who reaches the port can switch the devices")
	errs := make(chan error, 2)
	var background sync.WaitGroup
	background.Go(func() { service.Run(ctx) })
	background.Go(func() {
		if err := client.Run(ctx, cfg.Topics.Subscriptions(), service.HandleMessage); err != nil {
			errs <- fmt.Errorf("MQTT client: %w", err)
		}
	})
	go func() {
		logger.Info("tasmota-zigbee-web started", "version", version, "addr", cfg.HTTPAddr, "basePath", cfg.BasePath,
			"mqttBroker", cfg.MQTT.Broker.String(), "bridge", cfg.Topics.Name(), "timeZone", cfg.Location.String())
		errs <- server.ListenAndServe()
	}()

	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	stop()
	hub.Close() // ends the event streams, so Shutdown does not wait for them
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = server.Shutdown(shutdownCtx)
	background.Wait()
	return err
}

// healthcheck is the Docker health check of the distroless image (no shell,
// no wget): GET /healthz of the running program on the local port.
func healthcheck() int {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8090"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid HTTP_ADDR:", err)
		return 1
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "unhealthy:", resp.Status)
		return 1
	}
	return 0
}
