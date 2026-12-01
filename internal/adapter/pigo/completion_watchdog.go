package pigo

import (
	"context"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

const (
	modelResponseIdle    = 3 * time.Minute
	modelCompletionDrain = 2 * time.Second
)

type idleDrainWatchdog struct {
	mu       sync.Mutex
	timer    *time.Timer
	idle     time.Duration
	draining bool
}

func newIdleDrainWatchdog(idle time.Duration, cancel context.CancelCauseFunc, cancelHTTP context.CancelFunc) *idleDrainWatchdog {
	w := &idleDrainWatchdog{idle: idle}
	w.timer = time.AfterFunc(idle, func() {
		w.mu.Lock()
		draining := w.draining
		w.mu.Unlock()
		if draining {
			// Leave Pi's request alive so its reader can finish the
			// response already declared complete by the endpoint.
			cancelHTTP()
			return
		}
		cancel(run.ErrModelIdle)
	})
	return w
}

func (w *idleDrainWatchdog) progress() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.draining && w.timer.Stop() {
		w.timer.Reset(w.idle)
	}
}

func (w *idleDrainWatchdog) startDrain() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.draining && w.timer.Stop() {
		w.draining = true
		w.timer.Reset(min(modelCompletionDrain, w.idle))
	}
}

func (w *idleDrainWatchdog) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.timer.Stop()
}
