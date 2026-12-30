package engine

import "sync"

// sharedRead answers callers that come at the same time from one read. A
// caller only gets a read that began after it asked, so the socket it looks
// for, which exists by then, is in it.
type sharedRead[T any] struct {
	mu      sync.Mutex
	next    *pendingRead[T] // not begun
	reading sync.Mutex
}

type pendingRead[T any] struct {
	done  chan struct{}
	value T
}

func (s *sharedRead[T]) get(read func() T) T {
	s.mu.Lock()
	r := s.next
	if r != nil {
		s.mu.Unlock()
		<-r.done
		return r.value
	}
	r = &pendingRead[T]{done: make(chan struct{})}
	s.next = r
	s.mu.Unlock()

	s.reading.Lock()
	defer s.reading.Unlock()
	defer close(r.done)
	s.mu.Lock()
	s.next = nil
	s.mu.Unlock()
	r.value = read()
	return r.value
}
