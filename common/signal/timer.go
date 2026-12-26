package signal

import (
	"context"
	"sync"
	"time"
)

type ActivityUpdater interface {
	Update()
}

type ActivityTimer struct {
	mu        sync.Mutex
	ctx       context.Context
	cancel    context.CancelFunc
	cancelled bool
	timer     *time.Timer
	timeout   time.Duration
	start     time.Time
	stop      func() bool
}

func (t *ActivityTimer) Update() {
	t.mu.Lock()
	if t.cancelled || t.ctx.Err() != nil {
		t.mu.Unlock()
		return
	}
	t.start = time.Now()
	t.timer.Reset(t.timeout)
	t.mu.Unlock()
}

func (t *ActivityTimer) contextAfterFunc() {
	t.mu.Lock()
	if t.cancelled {
		t.mu.Unlock()
		return
	}
	t.cancelled = true
	t.timer.Stop()
	ctxErr := t.ctx.Err()
	t.mu.Unlock()
	if ctxErr == nil {
		t.cancel()
	}
}

func (t *ActivityTimer) timerAfterFunc() {
	t.mu.Lock()
	if t.cancelled {
		t.mu.Unlock()
		return
	}
	t.cancelled = true
	t.stop()
	ctxErr := t.ctx.Err()
	t.mu.Unlock()
	if ctxErr == nil {
		t.cancel()
	}
}

func (t *ActivityTimer) SetTimeout(timeout time.Duration) {
	if timeout == 0 { // backward compatibility
		t.timerAfterFunc()
		return
	}
	t.mu.Lock()
	if t.cancelled || t.ctx.Err() != nil {
		t.mu.Unlock()
		return
	}
	t.timer.Reset(timeout - time.Since(t.start))
	t.timeout = timeout
	t.mu.Unlock()
}

func CancelAfterInactivity(ctx context.Context, cancel context.CancelFunc, timeout time.Duration) *ActivityTimer {
	t := &ActivityTimer{
		ctx:     ctx,
		cancel:  cancel,
		timeout: timeout,
		start:   time.Now(),
	}
	t.mu.Lock()
	t.stop = context.AfterFunc(ctx, t.contextAfterFunc)
	t.timer = time.AfterFunc(timeout, t.timerAfterFunc)
	t.mu.Unlock()
	if timeout == 0 { // backward compatibility
		t.timerAfterFunc()
	}
	return t
}
