// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package syslog sends the log to a syslog server, for example the Phylax
// Syslog Service (github.com/Noschvie/phylax-syslog-service), as RFC 5424
// messages over UDP.
package syslog

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	// hostname is the name under which a server lists the messages. The one of
	// the container would change with every update.
	hostname = "tasmota-zigbee-web"
	// facility is "daemon".
	facility = 3
	// componentKey is the attribute of a logger that becomes the tag.
	componentKey = "component"

	queueSize   = 1000
	redialAfter = time.Minute      // the name of the server may get a new address
	warnEvery   = 10 * time.Minute // while messages get lost
)

// Sender sends messages in the background: a server that is slow or gone never
// delays the program. Create it with New.
type Sender struct {
	address string
	logger  *slog.Logger
	retry   time.Duration // between attempts to resolve the address

	queue  chan []byte
	ctx    context.Context // ends the attempts
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.RWMutex // closed and the queue
	closed bool

	conn   net.Conn // used by run only, like the following
	dialed time.Time
	warned time.Time
}

// New returns a sender to address (host:port). Its own problems go to logger,
// which must not use the sender.
func New(address string, logger *slog.Logger) *Sender {
	s := &Sender{address: address, logger: logger, retry: 5 * time.Second, queue: make(chan []byte, queueSize), done: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	go s.run()
	return s
}

// Close sends the waiting messages, but gives up after the timeout.
func (s *Sender) Close(timeout time.Duration) {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()
	timer := time.AfterFunc(timeout, s.cancel)
	defer timer.Stop()
	<-s.done
	s.cancel()
}

// enqueue drops the message if the queue is full.
func (s *Sender) enqueue(message []byte) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return
	}
	select {
	case s.queue <- message:
	default:
	}
}

func (s *Sender) run() {
	defer close(s.done)
	defer func() {
		if s.conn != nil {
			_ = s.conn.Close()
		}
	}()
	for message := range s.queue {
		if !s.dial() {
			return
		}
		// A refused message is only noticed with the next one, so that one is
		// sent again.
		if _, err := s.conn.Write(message); err != nil {
			s.warn(err)
			_, _ = s.conn.Write(message)
		}
	}
}

// dial waits until the address is known, or returns false at the end.
func (s *Sender) dial() bool {
	if s.conn != nil && time.Since(s.dialed) < redialAfter {
		return true
	}
	for {
		conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(s.ctx, "udp", s.address)
		if err == nil {
			if s.conn != nil {
				_ = s.conn.Close()
			}
			s.conn, s.dialed = conn, time.Now()
			return true
		}
		if s.ctx.Err() != nil {
			return false
		}
		s.warn(err)
		if s.conn != nil { // keep the known address
			s.dialed = time.Now()
			return true
		}
		select {
		case <-s.ctx.Done():
			return false
		case <-time.After(s.retry):
		}
	}
}

func (s *Sender) warn(err error) {
	if s.warned.IsZero() || time.Since(s.warned) >= warnEvery {
		s.warned = time.Now()
		s.logger.Warn("the syslog server does not take messages", "address", s.address, "error", err.Error())
	}
}

// Handler returns a handler for the program log. Times are in location.
func (s *Sender) Handler(level slog.Leveler, location *time.Location) slog.Handler {
	h := &handler{sender: s, location: location, tag: "-", mu: new(sync.Mutex), text: new(bytes.Buffer)}
	h.attrs = slog.NewTextHandler(h.text, &slog.HandlerOptions{Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && (a.Key == slog.TimeKey || a.Key == slog.LevelKey || a.Key == slog.MessageKey) {
				return slog.Attr{} // in the header, or written before the attributes
			}
			return a
		}})
	return h
}

// handler writes "message key=value …" with the component as tag.
type handler struct {
	sender   *Sender
	location *time.Location
	tag      string
	attrs    slog.Handler // writes the attributes to text
	mu       *sync.Mutex  // guards text
	text     *bytes.Buffer
}

func (h *handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.attrs.Enabled(ctx, level)
}

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	h.text.Reset()
	err := h.attrs.Handle(ctx, r)
	attrs := strings.TrimSpace(h.text.String())
	h.mu.Unlock()
	if err != nil {
		return err
	}
	text := r.Message
	if attrs != "" {
		text += " " + attrs
	}
	// <PRI>VERSION TIMESTAMP HOSTNAME APP-NAME PROCID MSGID STRUCTURED-DATA MSG
	h.sender.enqueue(fmt.Appendf(nil, "<%d>1 %s %s %s - - - %s", facility*8+severity(r.Level),
		r.Time.In(h.location).Format("2006-01-02T15:04:05.000Z07:00"), hostname, h.tag, text))
	return nil
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	var rest []slog.Attr
	for _, a := range attrs {
		if a.Key == componentKey {
			next.tag = a.Value.String()
		} else {
			rest = append(rest, a)
		}
	}
	next.attrs = h.attrs.WithAttrs(rest)
	return &next
}

func (h *handler) WithGroup(name string) slog.Handler {
	next := *h
	next.attrs = h.attrs.WithGroup(name)
	return &next
}

func severity(level slog.Level) int {
	switch {
	case level >= slog.LevelError:
		return 3
	case level >= slog.LevelWarn:
		return 4
	case level >= slog.LevelInfo:
		return 6
	default:
		return 7
	}
}
