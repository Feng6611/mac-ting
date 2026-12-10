package core

import (
	"sync"

	"ting/internal/model"
)

type subscription struct {
	mu      sync.Mutex
	pending []model.Event
	seen    map[model.Event]bool
	wake    chan struct{}
	done    chan struct{}
	stopped bool
}

func (s *Service) Subscribe(fn func(model.Event)) func() {
	sub := &subscription{seen: make(map[model.Event]bool), wake: make(chan struct{}, 1), done: make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || fn == nil {
		return func() {}
	}
	s.subs[sub] = struct{}{}
	go sub.deliver(fn)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[sub]; ok {
			delete(s.subs, sub)
			sub.stop()
		}
	}
}

func (s *Service) emit(event model.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(event)
}

func (s *Service) emitLocked(event model.Event) {
	for sub := range s.subs {
		sub.mu.Lock()
		if !sub.seen[event] {
			sub.pending = append(sub.pending, event)
			sub.seen[event] = true
		}
		sub.mu.Unlock()
		select {
		case sub.wake <- struct{}{}:
		default:
		}
	}
}

func (sub *subscription) deliver(fn func(model.Event)) {
	for {
		select {
		case <-sub.done:
			return
		case <-sub.wake:
			sub.mu.Lock()
			pending := sub.pending
			sub.pending = nil
			clear(sub.seen)
			sub.mu.Unlock()
			for _, event := range pending {
				sub.mu.Lock()
				stopped := sub.stopped
				sub.mu.Unlock()
				if stopped {
					return
				}
				fn(event)
			}
		}
	}
}

func (sub *subscription) stop() {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	sub.stopped = true
	sub.pending = nil
	close(sub.done)
}
