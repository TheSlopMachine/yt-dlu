package cache

import (
	"context"
	"sync"
)

type call struct {
	done  chan struct{}
	value any
	err   error
}

// Group coalesces duplicate in-flight work for the same key.
// Each caller can cancel its own wait via ctx without canceling sibling callers.
type Group struct {
	mutex sync.Mutex
	calls map[string]*call
}

// Do executes function once per active key and shares the result with every
// concurrent caller waiting on that key.
func (group *Group) Do(ctx context.Context, key string, function func(context.Context) (any, error)) (any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	group.mutex.Lock()
	if group.calls == nil {
		group.calls = make(map[string]*call)
	}
	if existing, found := group.calls[key]; found {
		group.mutex.Unlock()
		select {
		case <-existing.done:
			return existing.value, true, existing.err
		case <-ctx.Done():
			return nil, true, ctx.Err()
		}
	}
	active := &call{done: make(chan struct{})}
	group.calls[key] = active
	group.mutex.Unlock()

	go func() {
		defer func() {
			group.mutex.Lock()
			delete(group.calls, key)
			group.mutex.Unlock()
			close(active.done)
		}()
		active.value, active.err = function(context.WithoutCancel(ctx))
	}()

	select {
	case <-active.done:
		return active.value, false, active.err
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}
