// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command tasmota-zigbee-web is a web interface for the Zigbee devices of
// Tasmota bridges.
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

	"github.com/noschvie/tasmota-zigbee-web/internal/auth"
	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/config"
	"github.com/noschvie/tasmota-zigbee-web/internal/files"
	"github.com/noschvie/tasmota-zigbee-web/internal/knx"
	"github.com/noschvie/tasmota-zigbee-web/internal/live"
	"github.com/noschvie/tasmota-zigbee-web/internal/mqtt"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/syslog"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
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
	var output slog.Handler = slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				a.Value = slog.TimeValue(a.Value.Time().In(cfg.Location))
			}
			return a
		},
	})
	if cfg.SyslogAddress != "" {
		sender := syslog.New(cfg.SyslogAddress, slog.New(output))
		defer sender.Close(2 * time.Second)
		output = slog.NewMultiHandler(output, sender.Handler(cfg.LogLevel, cfg.Location))
	}
	logger := slog.New(output)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The devices can be controlled without the files, so problems with them
	// only cost their content after a restart.
	if err := files.Check(cfg.DataDir); err != nil {
		logger.Warn("clusters, groups and KNX addresses are lost with the next restart: check DATA_DIR and its owner", "dataDir", cfg.DataDir, "error", err.Error())
	}
	var bridges []*bridge
	client := mqtt.New(cfg.MQTT, logger.With("component", "mqtt"), func(s mqtt.State) {
		for _, b := range bridges {
			b.service.ConnectionChanged(s.Phase == mqtt.Connected, s.Problem(b.topics.Subscriptions()))
		}
	})
	var filters, names []string
	for i, topics := range cfg.Bridges {
		bridges = append(bridges, newBridge(cfg, topics, i == 0, client.Publish, logger))
		filters, names = append(filters, topics.Subscriptions()...), append(names, topics.Name())
	}

	pages := web.Dependencies{
		BasePath: cfg.BasePath, Version: version, Location: cfg.Location, Logger: logger.With("component", "web"),
	}
	if cfg.OIDC != nil {
		pages.Auth = auth.New(*cfg.OIDC)
	}
	var knxModule *knx.Module
	if cfg.KNX != nil {
		deps := knx.Dependencies{Logger: logger.With("component", "knx")}
		for _, b := range bridges {
			file := files.KNX(b.dir)
			links, err := file.Load()
			if err != nil {
				logger.Error("the file with the KNX group addresses could not be read; enter them again", "bridge", b.topics.Name(), "error", err.Error())
			}
			deps.Bridges = append(deps.Bridges, knx.Bridge{Name: b.topics.Name(), State: b.store, Commands: b.service, Live: b.hub, Links: links, Save: file.Save})
		}
		knxModule = knx.New(*cfg.KNX, deps)
	}
	for _, b := range bridges {
		page := web.Bridge{Name: b.topics.Name(), State: b.store, Commands: b.service, Live: b.hub}
		if knxModule != nil {
			page.KNX = knxModule.Of(page.Name)
		}
		pages.Bridges = append(pages.Bridges, page)
	}

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           web.NewHandler(pages),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	if cfg.OIDC != nil {
		logger.Info("sign-in with Keycloak", "issuer", cfg.OIDC.IssuerURL, "client", cfg.OIDC.ClientID, "role", cfg.OIDC.RequiredRole)
	} else {
		logger.Warn("sign-in is disabled (AUTH_DISABLED): everyone who reaches the port can switch the devices")
	}
	errs := make(chan error, 2)
	var background sync.WaitGroup
	for _, b := range bridges {
		background.Go(func() { b.service.Run(ctx) })
	}
	background.Go(func() {
		if err := client.Run(ctx, filters, func(topic string, payload []byte, retained bool) {
			for _, b := range bridges {
				if kind, _ := b.topics.Split(topic); kind != tasmota.Unknown {
					b.service.HandleMessage(topic, payload, retained)
				}
			}
		}); err != nil {
			errs <- fmt.Errorf("MQTT client: %w", err)
		}
	})
	if knxModule != nil {
		background.Go(func() {
			if err := knxModule.Run(ctx); err != nil {
				logger.Error("the KNX module has stopped", "error", err.Error())
			}
		})
	}
	go func() {
		logger.Info("tasmota-zigbee-web started", "version", version, "addr", cfg.HTTPAddr, "basePath", cfg.BasePath,
			"mqttBroker", cfg.MQTT.Broker.String(), "bridges", names, "timeZone", cfg.Location.String())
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
	for _, b := range bridges {
		b.hub.Close() // ends the event streams, so Shutdown does not wait for them
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = server.Shutdown(shutdownCtx)
	background.Wait()
	return err
}

// bridge is one Zigbee bridge: a network of its own, with its own devices,
// groups and command queue.
type bridge struct {
	topics  tasmota.Topics
	dir     string // of its files
	hub     *live.Hub
	store   *state.Store
	service *commands.Service
}

// newBridge reads the files of a bridge. The first bridge gets those of older
// versions, which knew only one.
func newBridge(cfg config.Config, topics tasmota.Topics, first bool, publish commands.Publisher, logger *slog.Logger) *bridge {
	b := &bridge{topics: topics, hub: live.NewHub()}
	log := logger.With("bridge", topics.Name())
	var err error
	if b.dir, err = files.Bridge(cfg.DataDir, topics.Name()); err != nil {
		log.Error("the directory of the bridge could not be created", "error", err.Error())
	}
	if first {
		moved, err := files.Adopt(cfg.DataDir, b.dir)
		if len(moved) > 0 {
			log.Info("the files of the previous version now belong to this bridge", "files", moved, "dir", b.dir)
		}
		if err != nil {
			log.Error("files of the previous version could not be moved to this bridge", "dir", b.dir, "error", err.Error())
		}
	}
	clusterFile, groupFile := files.Clusters(b.dir), files.Groups(b.dir)
	clusters, err := clusterFile.Load()
	if err != nil {
		log.Error("the cluster file could not be read; probe the devices again", "error", err.Error())
	}
	groups, err := groupFile.Load()
	if err != nil {
		log.Error("the group file could not be read; read the groups from the devices again", "error", err.Error())
	}
	b.store = state.New(topics.Name(), clusters, groups, b.hub.Publish)
	b.service = commands.New(topics, b.store, publish, commands.Files{Clusters: clusterFile.Save, Groups: groupFile.Save}, commands.Timeouts{}, logger.With("component", "commands"))
	return b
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
