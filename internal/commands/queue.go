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

// request is what a job sends and which answer it needs.
type request struct {
	command tasmota.Command
	match   matcher
	// readback is sent some time after the command, for bridges that do not
	// ask the device for its new value; nil if not needed.
	readback *tasmota.Command
}

// job is one command. prepare runs right before sending, so that it sees the
// current short address of a device.
type job struct {
	prepare func() (request, error)
	timeout time.Duration
	// background jobs wait until no other job is waiting.
	background bool

	id     uint64
	epoch  int
	match  matcher
	name   string     // of the command, once it runs
	result chan error // buffered, receives exactly one value
}

// queue runs one command at a time: Tasmota answers without a request id, and
// some answers do not even name the device.
type queue struct {
	topics  tasmota.Topics
	publish Publisher
	logger  *slog.Logger
	jobs    chan *job
	// background holds automatic queries; actions of users go first.
	background    chan *job
	readbackAfter time.Duration

	mu      sync.Mutex
	epoch   int // grows with every interruption
	lastID  uint64
	current *job
	answer  chan error // of the current job, buffered
	// done has the results of all commands; Running and Waiting are not kept.
	done Stats
}

func (q *queue) stats() Stats {
	q.mu.Lock()
	defer q.mu.Unlock()
	stats := q.done
	stats.Waiting = len(q.jobs) + len(q.background)
	if q.current != nil {
		stats.Running = q.current.name
	}
	return stats
}

func newQueue(topics tasmota.Topics, publish Publisher, readbackAfter time.Duration, logger *slog.Logger) *queue {
	return &queue{topics: topics, publish: publish, readbackAfter: readbackAfter, logger: logger,
		jobs: make(chan *job, queueSize), background: make(chan *job, queueSize)}
}

// add puts a job into the queue; its result arrives on the returned channel.
func (q *queue) add(j *job) (<-chan error, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.lastID++
	j.id, j.epoch, j.result = q.lastID, q.epoch, make(chan error, 1)
	jobs := q.jobs
	if j.background {
		jobs = q.background
	}
	select {
	case jobs <- j:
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
		var j *job
		select {
		case j = <-q.jobs:
		default:
			select {
			case <-ctx.Done():
				return
			case j = <-q.jobs:
			case j = <-q.background:
			}
		}
		j.result <- q.execute(ctx, j)
	}
}

func (q *queue) execute(ctx context.Context, j *job) error {
	request, err := j.prepare()
	if err != nil {
		return err
	}

	q.mu.Lock()
	if j.epoch != q.epoch {
		q.mu.Unlock()
		return ErrInterrupted
	}
	j.match, j.name = request.match, request.command.Name
	answer := make(chan error, 1)
	q.current, q.answer = j, answer // before publishing: the answer can be fast
	q.mu.Unlock()

	start := time.Now()
	err = q.send(ctx, request.command)
	if err == nil {
		err = q.wait(ctx, j.timeout, request.readback, answer)
	}
	q.mu.Lock()
	if q.current == j {
		q.current = nil
	}
	if err == nil {
		q.done.Succeeded++
		q.done.LastAnswer = time.Now()
	} else if ctx.Err() == nil {
		q.done.Failed++
		q.done.LastFailure = Failure{Command: j.name, Error: err.Error(), At: time.Now()}
	}
	q.mu.Unlock()

	log := q.logger.With("requestId", j.id, "bridge", q.topics.Name(), "command", request.command.Name,
		"durationMs", time.Since(start).Milliseconds())
	if err != nil {
		log.Warn("command failed", "error", err.Error())
	} else {
		log.Debug("command done")
	}
	return err
}

// wait returns the result of the current job.
func (q *queue) wait(ctx context.Context, timeout time.Duration, readback *tasmota.Command, answer <-chan error) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var readNow <-chan time.Time
	if readback != nil {
		readTimer := time.NewTimer(q.readbackAfter)
		defer readTimer.Stop()
		readNow = readTimer.C
	}
	for {
		select {
		case err := <-answer:
			return err
		case <-readNow:
			if err := q.send(ctx, *readback); err != nil {
				return err
			}
		case <-timer.C:
			return ErrTimeout
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (q *queue) send(ctx context.Context, command tasmota.Command) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := q.publish(ctx, q.topics.Command(command.Name), command.Payload); err != nil {
		return fmt.Errorf("the command could not be sent: %w", err)
	}
	return nil
}
