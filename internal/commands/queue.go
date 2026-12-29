// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// queueSize limits the waiting commands.
const queueSize = 32

// publishTimeout limits handing a command to the broker connection.
const publishTimeout = 3 * time.Second

var (
	// ErrTimeout means the expected answer did not arrive in time.
	ErrTimeout = errors.New("no answer in time")
	// ErrInterrupted means the broker or the bridge went away. A waiting
	// command is dropped then and never sent after the reconnect.
	ErrInterrupted = errors.New("the connection to the bridge was interrupted")
	// ErrQueueFull means too many commands are waiting.
	ErrQueueFull = errors.New("too many commands are waiting")
)

// matcher looks at every message after the command was sent. It returns true
// when the command has succeeded, or the error that ends it.
type matcher func(tasmota.Message) (bool, error)

// job is one command. prepare runs right before sending, so that it sees the
// current short address of a device.
type job struct {
	prepare func() (tasmota.Command, matcher, error)
	timeout time.Duration

	id     uint64
	epoch  int
	match  matcher
	result chan error // buffered, receives exactly one value
}

// queue runs one command at a time: Tasmota answers without a request id, and
// some answers do not even name the device.
type queue struct {
	topics  tasmota.Topics
	publish Publisher
	logger  *slog.Logger
	jobs    chan *job

	mu      sync.Mutex
	epoch   int // grows with every interruption
	lastID  uint64
	current *job
	answer  chan error // of the current job, buffered
}

func newQueue(topics tasmota.Topics, publish Publisher, logger *slog.Logger) *queue {
	return &queue{topics: topics, publish: publish, logger: logger, jobs: make(chan *job, queueSize)}
}

// add puts a job into the queue; its result arrives on the returned channel.
func (q *queue) add(j *job) (<-chan error, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.lastID++
	j.id, j.epoch, j.result = q.lastID, q.epoch, make(chan error, 1)
	select {
	case q.jobs <- j:
		return j.result, nil
	default:
		return nil, ErrQueueFull
	}
}

// interrupt ends the current job and drops all waiting ones.
func (q *queue) interrupt() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.epoch++
	q.finish(ErrInterrupted)
}

// finish ends the current job; mu is held.
func (q *queue) finish(err error) {
	if q.current != nil {
		q.current = nil
		q.answer <- err
	}
}

// handle offers a received message to the current job.
func (q *queue) handle(message tasmota.Message) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.current == nil {
		return
	}
	if done, err := q.current.match(message); done || err != nil {
		q.finish(err)
	}
}

func (q *queue) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-q.jobs:
			j.result <- q.execute(ctx, j)
		}
	}
}

func (q *queue) execute(ctx context.Context, j *job) error {
	command, match, err := j.prepare()
	if err != nil {
		return err
	}

	q.mu.Lock()
	if j.epoch != q.epoch {
		q.mu.Unlock()
		return ErrInterrupted
	}
	j.match = match
	answer := make(chan error, 1)
	q.current, q.answer = j, answer // before publishing: the answer can be fast
	q.mu.Unlock()

	start := time.Now()
	err = q.send(ctx, command)
	if err == nil {
		timer := time.NewTimer(j.timeout)
		defer timer.Stop()
		select {
		case err = <-answer:
		case <-timer.C:
			err = ErrTimeout
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	q.mu.Lock()
	if q.current == j {
		q.current = nil
	}
	q.mu.Unlock()

	log := q.logger.With("requestId", j.id, "bridge", q.topics.Name(), "command", command.Name,
		"durationMs", time.Since(start).Milliseconds())
	if err != nil {
		log.Warn("command failed", "error", err.Error())
	} else {
		log.Debug("command done")
	}
	return err
}

func (q *queue) send(ctx context.Context, command tasmota.Command) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := q.publish(ctx, q.topics.Command(command.Name), command.Payload); err != nil {
		return fmt.Errorf("the command could not be sent: %w", err)
	}
	return nil
}
