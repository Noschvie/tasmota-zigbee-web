// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package mqtt

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/noschvie/tasmota-zigbee-web/internal/config"
	"github.com/noschvie/tasmota-zigbee-web/internal/simbridge"
)

func start(t *testing.T, password string) (*Client, *simbridge.Bridge, chan string) {
	t.Helper()
	bridge, err := simbridge.Start("127.0.0.1:0", "bridge", "zigbee", "secret")
	if err != nil {
		t.Fatal(err)
	}
	client := New(config.MQTTConfig{
		Broker: &url.URL{Scheme: "mqtt", Host: bridge.Address()}, Username: "zigbee", Password: password, ClientID: "test",
	}, slog.New(slog.DiscardHandler), nil)
	messages := make(chan string, 10)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = client.Run(ctx, []string{"stat/bridge/#", "tele/bridge/#"}, func(topic string, payload []byte, retained bool) {
			text := topic + " " + string(payload)
			if retained {
				text += " retained"
			}
			messages <- text
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return client, bridge, messages
}

func receive(t *testing.T, messages chan string) string {
	t.Helper()
	select {
	case message := <-messages:
		return message
	case <-time.After(10 * time.Second):
		t.Fatal("no message")
		return ""
	}
}

func TestSubscribeAndPublish(t *testing.T) {
	client, _, messages := start(t, "secret")
	if got := receive(t, messages); got != "tele/bridge/LWT Online retained" {
		t.Errorf("message = %s", got)
	}
	if err := client.Publish(t.Context(), "cmnd/bridge/SetOption83", ""); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, messages); got != `stat/bridge/RESULT {"SetOption83":"OFF"}` {
		t.Errorf("answer = %s", got)
	}
}

// A refused subscription only affects the bridge it belongs to.
func TestRefusedSubscription(t *testing.T) {
	server := mochi.New(&mochi.Options{Logger: slog.New(slog.DiscardHandler)})
	rules := auth.ACLRules{{Username: "zigbee", Filters: auth.Filters{"stat/a/#": auth.ReadWrite, "stat/b/#": auth.Deny}}}
	if err := server.AddHook(new(auth.Hook), &auth.Options{Ledger: &auth.Ledger{Auth: auth.AuthRules{{Username: "zigbee", Allow: true}}, ACL: rules}}); err != nil {
		t.Fatal(err)
	}
	listener := listeners.NewTCP(listeners.Config{ID: "tcp", Address: "127.0.0.1:0"})
	if err := errors.Join(server.AddListener(listener), server.Serve()); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := New(config.MQTTConfig{Broker: &url.URL{Scheme: "mqtt", Host: listener.Address()}, Username: "zigbee", ClientID: "test"},
		slog.New(slog.DiscardHandler), nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = client.Run(ctx, []string{"stat/a/#", "stat/b/#"}, func(string, []byte, bool) {})
		close(done)
	}()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(10 * time.Second); client.State().Problem([]string{"stat/b/#"}) == ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not refused")
		}
	}
	if problem := client.State().Problem([]string{"stat/a/#"}); problem != "" || client.State().Phase != Connected {
		t.Errorf("the allowed subscription has the problem %q", problem)
	}
}

// A refused login is a disconnected state with the reason, without the
// password, and commands fail at once instead of waiting.
func TestRefusedLogin(t *testing.T) {
	client, bridge, _ := start(t, "wrong-pass")
	for deadline := time.Now().Add(10 * time.Second); client.State().Phase != Disconnected; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still not refused")
		}
	}
	if s := client.State(); s.Error == "" || strings.Contains(s.Error, "wrong-pass") {
		t.Errorf("error = %q", s.Error)
	}
	if err := client.Publish(t.Context(), "cmnd/bridge/ZbSend", "{}"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("publish = %v", err)
	}
	if got := bridge.Commands(); len(got) != 0 {
		t.Errorf("commands = %v", got)
	}
}
