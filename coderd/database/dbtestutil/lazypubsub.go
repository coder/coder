package dbtestutil

import (
	"sync"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database/pubsub"
)

// lazyPubsub starts a PostgreSQL pubsub on first use. The pubsub holds a
// PostgreSQL connection of its own for LISTEN and runs a latency probe, which
// is wasted work for a test that never subscribes or publishes.
type lazyPubsub struct {
	start func() (pubsub.Pubsub, error)

	mu     sync.Mutex
	ps     pubsub.Pubsub
	closed bool
}

func (l *lazyPubsub) get() (pubsub.Pubsub, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, xerrors.New("pubsub is closed")
	}
	if l.ps == nil {
		ps, err := l.start()
		if err != nil {
			return nil, xerrors.Errorf("start pubsub: %w", err)
		}
		l.ps = ps
	}
	return l.ps, nil
}

func (l *lazyPubsub) Subscribe(event string, listener pubsub.Listener) (func(), error) {
	ps, err := l.get()
	if err != nil {
		return nil, err
	}
	return ps.Subscribe(event, listener)
}

func (l *lazyPubsub) SubscribeWithErr(event string, listener pubsub.ListenerWithErr) (func(), error) {
	ps, err := l.get()
	if err != nil {
		return nil, err
	}
	return ps.SubscribeWithErr(event, listener)
}

func (l *lazyPubsub) Publish(event string, message []byte) error {
	ps, err := l.get()
	if err != nil {
		return err
	}
	return ps.Publish(event, message)
}

func (l *lazyPubsub) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.ps == nil {
		return nil
	}
	return l.ps.Close()
}
