package chatd

import (
	"context"
	"time"

	"golang.org/x/xerrors"
)

// WaitUntilIdleForTest waits for background chat work tracked by the server to
// finish without shutting the server down. Tests use this to assert final
// database state only after asynchronous chat processing has completed.
// Close waits for the same tracked work, but also stops the server. It returns
// an error if ctx ends first.
func WaitUntilIdleForTest(ctx context.Context, server *Server) error {
	// Close can detach the manager without an idle transition. Recheck on
	// real time as a fallback, since tests may not advance the server clock.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for worker := server.chatWorker; worker != nil; {
		worker.mu.Lock()
		manager := worker.manager
		worker.mu.Unlock()
		if manager == nil {
			break
		}
		idle := manager.idleWait()
		if idle == nil {
			break
		}
		select {
		case <-idle:
		case <-ticker.C:
		case <-ctx.Done():
			return xerrors.Errorf("wait for the chat worker to go idle: %w", ctx.Err())
		}
	}
	drained := make(chan struct{})
	go func() {
		server.drainInflight()
		close(drained)
	}()
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return xerrors.Errorf("wait for tracked chat work to finish: %w", ctx.Err())
	}
}
