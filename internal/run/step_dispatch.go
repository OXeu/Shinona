package run

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	queueInterval            = 5 * time.Second
	DefaultWorkerConcurrency = 64
)

var errStepQueueFull = errors.New("local step queue is full")

// LocalStepDispatcher runs step events in the server process.
type LocalStepDispatcher struct {
	ctx     context.Context
	cancel  context.CancelFunc
	queue   chan StepEvent
	runner  *StepRunner
	slots   int
	workers sync.WaitGroup
	mu      sync.Mutex
	queued  map[string]bool
}

// NewLocalStepDispatcher constructs a dispatcher. Call Start after wiring its dependencies.
func NewLocalStepDispatcher(ctx context.Context, runner StepRunner, parallelism int) *LocalStepDispatcher {
	parallelism = max(1, parallelism)
	ctx, cancel := context.WithCancel(ctx)
	d := &LocalStepDispatcher{
		ctx: ctx, cancel: cancel, runner: &runner, slots: parallelism,
		queue: make(chan StepEvent, 2*parallelism), queued: make(map[string]bool),
	}
	runner.Dispatcher = d
	if runner.Controls == nil {
		runner.Controls = &Controls{}
	}
	return d
}

// Start launches the consumers and recovery poller. Call it once before serving requests.
func (d *LocalStepDispatcher) Start() {
	for range d.slots {
		d.workers.Go(d.consume)
	}
	d.workers.Go(d.poll)
}

func (d *LocalStepDispatcher) DispatchStep(ctx context.Context, event StepEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ctx.Err(); err != nil {
		return err
	}
	if d.queued[event.RunID] {
		return nil
	}
	select {
	case d.queue <- event:
		d.queued[event.RunID] = true
		return nil
	default:
		return errStepQueueFull
	}
}

func (d *LocalStepDispatcher) consume() {
	for d.ctx.Err() == nil {
		select {
		case <-d.ctx.Done():
			return
		case event := <-d.queue:
			d.mu.Lock()
			delete(d.queued, event.RunID)
			d.mu.Unlock()
			if err := d.runner.ExecuteStep(d.ctx, event.RunID); err != nil && d.ctx.Err() == nil {
				d.runner.log().Warn("execute step event", "run_id", event.RunID, "error", err)
			}
		}
	}
}

func (d *LocalStepDispatcher) poll() {
	ticker := time.NewTicker(queueInterval)
	defer ticker.Stop()
	wake := d.runner.Controls.queueWake()
	for d.ctx.Err() == nil {
		d.sweep()
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
		case <-wake:
		}
	}
}

func (d *LocalStepDispatcher) sweep() {
	ctx, cancel := context.WithTimeout(d.ctx, queueInterval)
	defer cancel()
	if err := d.runner.SweepAndDispatch(ctx, cap(d.queue)); err != nil && d.ctx.Err() == nil && !errors.Is(err, errStepQueueFull) {
		d.runner.log().Warn("sweep turn steps", "error", err)
	}
}

func (d *LocalStepDispatcher) Close() {
	d.cancel()
	d.workers.Wait()
}
