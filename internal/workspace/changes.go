package workspace

import "sync"

const maxOwnerListeners = 12

type ownerChanges struct {
	mu        sync.Mutex
	listeners map[string]map[chan struct{}]struct{}
	count     int
}

// Subscribe observes invalidations. Receivers reload authorized state over
// HTTP, so replacing a pending notification does not discard state.
func (s *Service) Subscribe(owner string) (changes <-chan struct{}, stop func(), ok bool) {
	c := &s.changes
	c.mu.Lock()
	defer c.mu.Unlock()
	listeners := c.listeners[owner]
	if c.count >= 1024 || len(listeners) >= maxOwnerListeners {
		return nil, nil, false
	}
	if listeners == nil {
		listeners = make(map[chan struct{}]struct{})
		if c.listeners == nil {
			c.listeners = make(map[string]map[chan struct{}]struct{})
		}
		c.listeners[owner] = listeners
	}
	signal := make(chan struct{}, 1)
	listeners[signal] = struct{}{}
	c.count++
	return signal, sync.OnceFunc(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(listeners, signal)
		c.count--
		if len(listeners) == 0 {
			delete(c.listeners, owner)
		}
	}), true
}

func (c *ownerChanges) notify(owner string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for signal := range c.listeners[owner] {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}
