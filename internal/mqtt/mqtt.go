// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mqtt is the broker connection (paho autopaho, MQTT 5). It is
// established and kept in the background, so the pages work without a broker.
//
// Taken from the Phylax Syslog Viewer (github.com/Noschvie/phylax-syslog-service,
// viewer/internal/mqtt, commit cf5f0f3) and extended: several subscriptions,
// the retained flag, a callback for the connection state and publishing.
package mqtt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"

	"github.com/noschvie/tasmota-zigbee-web/internal/config"
)

const (
	keepAlive        = 60 // seconds
	connectTimeout   = 30 * time.Second
	subscribeTimeout = 10 * time.Second
	stopTimeout      = 2 * time.Second
)

// retryDelay is the pause between connect attempts (a variable for the tests).
var retryDelay = 5 * time.Second

// ErrNotConnected is returned by Publish without a broker connection.
var ErrNotConnected = errors.New("no connection to the MQTT broker")

// Handler receives the messages of the subscriptions, one after the other.
// It must not block.
type Handler func(topic string, payload []byte, retained bool)

// Phase is the state of the connection.
type Phase int

const (
	Connecting Phase = iota // first attempt, no result yet
	Connected
	Disconnected // lost or never established; retried in the background
)

// State is a snapshot of the connection for the pages.
type State struct {
	Phase  Phase
	Broker string    // address without credentials
	Since  time.Time // start of the phase
	// Error is why the broker is not connected.
	Error string
	// SubscribeErrors are why subscriptions of this connection failed, by
	// filter. The map is replaced, never changed.
	SubscribeErrors map[string]string
}

// Problem is why nothing arrives for the filters, "" if it does.
func (s State) Problem(filters []string) string {
	if s.Error != "" {
		return s.Error
	}
	for _, filter := range filters {
		if reason := s.SubscribeErrors[filter]; reason != "" {
			return reason
		}
	}
	return ""
}

// Client is the connection to one broker.
type Client struct {
	cfg    config.MQTTConfig
	logger *slog.Logger

	mu    sync.Mutex
	state State
	cm    *autopaho.ConnectionManager

	// onChange is called after every change of the state. notifyMu keeps the
	// calls in order; mu is not held, so onChange may use State and Publish.
	notifyMu sync.Mutex
	onChange func(State)
}

// New returns a client that does nothing until Run. onChange receives every
// change of the connection; nil is allowed.
func New(cfg config.MQTTConfig, logger *slog.Logger, onChange func(State)) *Client {
	if onChange == nil {
		onChange = func(State) {}
	}
	return &Client{cfg: cfg, logger: logger, onChange: onChange, state: State{Broker: cfg.Broker.String(), Since: time.Now()}}
}

// State returns the current state; safe for concurrent use.
func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// update changes the state and reports it.
func (c *Client) update(change func(*State)) {
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	c.mu.Lock()
	before := c.state
	change(&c.state)
	after := c.state
	c.mu.Unlock()
	if !reflect.DeepEqual(after, before) {
		c.onChange(after)
	}
}

// setPhase changes the phase. Since keeps the start of an outage through all
// failed attempts, and a connection loss without a reason keeps the one the
// broker gave before.
func (c *Client) setPhase(phase Phase, reason string) {
	c.update(func(s *State) {
		if s.Phase != phase {
			s.Phase, s.Since = phase, time.Now()
		}
		if reason != "" || phase == Connected {
			s.Error = reason
		}
		s.SubscribeErrors = nil
	})
}

func (c *Client) setError(reason string) {
	c.update(func(s *State) { s.Error = reason })
}

// setSubscribeErrors records the failed subscriptions of the connection that
// started at since; the late error of an earlier connection is ignored.
func (c *Client) setSubscribeErrors(since time.Time, reasons map[string]string) {
	c.update(func(s *State) {
		if s.Phase == Connected && s.Since.Equal(since) {
			s.SubscribeErrors = reasons
		}
	})
}

// Publish sends a command with QoS 0 on the current connection. Without one
// it fails at once: a command must never be sent later, after a reconnect
// (so PublishViaQueue must not be used here).
func (c *Client) Publish(ctx context.Context, topic, payload string) error {
	c.mu.Lock()
	cm, connected := c.cm, c.state.Phase == Connected
	c.mu.Unlock()
	if cm == nil || !connected {
		return ErrNotConnected
	}
	_, err := cm.Publish(ctx, &paho.Publish{Topic: topic, Payload: []byte(payload)})
	if errors.Is(err, autopaho.ConnectionDownError) {
		return ErrNotConnected
	}
	return err
}

// Run subscribes to the filters and passes the messages to handler until ctx
// ends. It reconnects and subscribes again after a connection loss.
func (c *Client) Run(ctx context.Context, filters []string, handler Handler) error {
	cfg, logger, broker := c.cfg, c.logger, c.cfg.Broker.String()
	// The connection outlives ctx for a clean disconnect.
	connCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()

	failing := false // log an outage once, not every retry
	client := autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{cfg.Broker},
		KeepAlive:                     keepAlive,
		CleanStartOnInitialConnection: true,
		ConnectTimeout:                connectTimeout,
		ReconnectBackoff:              autopaho.NewConstantBackoff(retryDelay),
		ConnectUsername:               cfg.Username,
		OnConnectionUp: func(cm *autopaho.ConnectionManager, _ *paho.Connack) {
			failing = false
			c.setPhase(Connected, "")
			logger.Info("MQTT connected", "broker", broker)
			go c.subscribe(connCtx, cm, filters, c.State().Since)
		},
		OnConnectionDown: func() bool {
			c.setPhase(Disconnected, "")
			logger.Warn("MQTT connection lost, reconnecting", "broker", broker)
			return true
		},
		OnConnectError: func(err error) {
			c.setPhase(Disconnected, err.Error())
			if !failing {
				logger.Warn("MQTT connect failed, retrying in the background", "broker", broker, "error", err.Error())
			}
			failing = true
		},
		ClientConfig: paho.ClientConfig{
			ClientID: cfg.ClientID,
			OnPublishReceived: []func(paho.PublishReceived) (bool, error){
				func(pr paho.PublishReceived) (bool, error) {
					handler(pr.Packet.Topic, pr.Packet.Payload, pr.Packet.Retain)
					return true, nil
				},
			},
			OnServerDisconnect: func(d *paho.Disconnect) {
				c.setError(fmt.Sprintf("closed by the broker (reason code %d)", d.ReasonCode))
				logger.Warn("MQTT broker closed the connection", "broker", broker, "reasonCode", d.ReasonCode)
			},
		},
	}
	if cfg.Password != "" {
		client.ConnectPassword = []byte(cfg.Password)
	}

	cm, err := autopaho.NewConnection(connCtx, client)
	if err != nil {
		c.setPhase(Disconnected, err.Error())
		return err
	}
	c.mu.Lock()
	c.cm = cm
	c.mu.Unlock()
	<-ctx.Done()
	stopCtx, stop := context.WithTimeout(connCtx, stopTimeout)
	defer stop()
	_ = cm.Disconnect(stopCtx) // not connected: nothing to close
	return nil
}

func (c *Client) subscribe(ctx context.Context, cm *autopaho.ConnectionManager, filters []string, since time.Time) {
	ctx, cancel := context.WithTimeout(ctx, subscribeTimeout)
	defer cancel()
	subscriptions := make([]paho.SubscribeOptions, len(filters))
	for i, filter := range filters {
		subscriptions[i] = paho.SubscribeOptions{Topic: filter}
	}
	answer, err := cm.Subscribe(ctx, &paho.Subscribe{Subscriptions: subscriptions})
	if err == nil || ctx.Err() == context.Canceled {
		return
	}
	reasons := map[string]string{}
	for i, filter := range filters {
		if answer == nil || len(answer.Reasons) != len(filters) {
			reasons[filter] = err.Error()
		} else if code := answer.Reasons[i]; code >= 0x80 { // the others work
			reasons[filter] = fmt.Sprintf("%s refused (reason code %d)", filter, code)
		}
	}
	c.setSubscribeErrors(since, reasons)
	c.logger.Error("MQTT subscribe failed", "filters", slices.Sorted(maps.Keys(reasons)), "error", err.Error())
}
