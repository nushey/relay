package app

import (
	"context"
	"slices"
	"sync"
)

type waiting struct {
	name, text string
	order      int
	paused     bool
	effect     effect
	replaced   func()
}

type pending struct {
	mu       sync.Mutex
	entered  int
	list     []waiting
	wake     context.CancelFunc
	stop     context.CancelFunc
	held     int
	released chan struct{}
}

func (p *pending) enter() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.entered++
	return p.entered
}

func (p *pending) add(w waiting) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.ContainsFunc(p.list, func(newer waiting) bool { return newer.name == w.name && newer.order > w.order }) {
		return
	}
	p.list = slices.DeleteFunc(p.list, func(old waiting) bool { return old.name == w.name })
	at := slices.IndexFunc(p.list, func(later waiting) bool { return later.order > w.order })
	if at < 0 {
		at = len(p.list)
	}
	p.list = slices.Insert(p.list, at, w)
	if p.wake != nil {
		p.wake()
	}
	if w.effect.scope == scopeConversation && p.stop != nil {
		p.stop()
	}
}

func (p *pending) next(beforeTurn bool) (waiting, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.list) == 0 || beforeTurn && p.stoppingLocked() {
		return waiting{}, false
	}
	w := p.list[0]
	p.list = p.list[1:]
	return w, true
}

func (p *pending) stoppingLocked() bool {
	return slices.ContainsFunc(p.list, func(w waiting) bool { return w.effect.scope == scopeConversation })
}

func (p *pending) stoppable(cancel context.CancelFunc) (done func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stoppingLocked() {
		cancel()
	}
	p.stop = cancel
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.stop = nil
	}
}

func (p *pending) wakeable() (ctx context.Context, done func()) {
	ctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.list) > 0 {
		cancel()
	}
	p.wake = cancel
	return ctx, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.wake = nil
		cancel()
	}
}

func (p *pending) hold() (release func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held == 0 {
		p.released = make(chan struct{})
	}
	p.held++
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.held--
		if p.held == 0 {
			close(p.released)
		}
	}
}

func (p *pending) settle(ctx context.Context) {
	p.mu.Lock()
	released := p.released
	p.mu.Unlock()
	if released == nil {
		return
	}
	select {
	case <-released:
	case <-ctx.Done():
	}
}
