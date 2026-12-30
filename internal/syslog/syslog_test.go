// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package syslog

import (
	"bytes"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

func listen(t *testing.T) (address string, receive func() string) {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn.LocalAddr().String(), func() string {
		t.Helper()
		buffer := make([]byte, 65535)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, _, err := conn.ReadFrom(buffer)
		if err != nil {
			t.Fatal(err)
		}
		return string(buffer[:n])
	}
}

func TestMessages(t *testing.T) {
	address, receive := listen(t)
	sender := New(address, slog.New(slog.DiscardHandler))
	defer sender.Close(time.Second)
	handler := sender.Handler(slog.LevelDebug, time.FixedZone("", 3600))
	logger := slog.New(handler)
	knx := logger.With("component", "knx")

	for _, test := range []struct {
		log        func()
		start, end string
	}{
		{func() { logger.Info("started") }, "<30>1 ", "+01:00 tasmota-zigbee-web - - - - started"},
		{func() { knx.Debug("KNX telegram received", "address", "1/1/1", "name", "Living room") }, "<31>1 ",
			`+01:00 tasmota-zigbee-web knx - - - KNX telegram received address=1/1/1 name="Living room"`},
		{func() { knx.With("device", "Lamp").Warn("a", "b", "line\nbreak") }, "<28>1 ", ` knx - - - a device=Lamp b="line\nbreak"`},
		{func() { knx.Error("a") }, "<27>1 ", " knx - - - a"},
	} {
		test.log()
		got := receive()
		if !strings.HasPrefix(got, test.start) || !strings.HasSuffix(got, test.end) {
			t.Errorf("got %q, want %q … %q", got, test.start, test.end)
		}
		stamp := strings.Fields(got)[1]
		if at, err := time.Parse(time.RFC3339Nano, stamp); err != nil || time.Since(at).Abs() > time.Minute {
			t.Errorf("time stamp %q: %v", stamp, err)
		}
	}
}

func TestLevel(t *testing.T) {
	address, receive := listen(t)
	sender := New(address, slog.New(slog.DiscardHandler))
	logger := slog.New(sender.Handler(slog.LevelInfo, time.UTC))
	logger.Debug("hidden")
	logger.Info("shown")
	sender.Close(time.Second) // sends what is waiting
	if got := receive(); !strings.HasSuffix(got, "shown") {
		t.Errorf("got %q", got)
	}
	logger.Info("after the end") // must not panic
}

// A server that cannot be found neither blocks the program nor its end.
func TestUnknownServer(t *testing.T) {
	var out bytes.Buffer
	sender := New("syslog.invalid:514", slog.New(slog.NewTextHandler(&out, nil)))
	logger := slog.New(sender.Handler(slog.LevelInfo, time.UTC))
	begin := time.Now()
	for range 2 * queueSize {
		logger.Info("lost")
	}
	if took := time.Since(begin); took > 2*time.Second {
		t.Errorf("logging took %s", took)
	}
	begin = time.Now()
	sender.Close(300 * time.Millisecond)
	if took := time.Since(begin); took > 3*time.Second {
		t.Errorf("closing took %s", took)
	}
}
