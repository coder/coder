package chatd

import (
	"context"
	"time"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
)

// automationTickInterval is how often each replica looks for automation
// work.
const automationTickInterval = 30 * time.Second

// automationWork is one kind of work that the automation loop runs every
// tick. Each kind claims its own rows, so replicas share the work.
type automationWork struct {
	name string
	tick func(ctx context.Context, now time.Time)
}

// automationLoop checks for work every automationTickInterval and, if
// automations already exist, at startup.
func (w *chatWorker) automationLoop(ctx context.Context, startup database.GetChatWorkerStartupStateRow) {
	schedule := automationWork{name: "schedule", tick: w.server.tickSchedules}
	eventWork := []automationWork{
		{name: "event_poll", tick: w.server.tickEventPolls},
		{name: "event_drain", tick: w.server.tickEventDrains},
		{name: "webhook_renew", tick: w.server.tickWebhookRenewals},
	}
	// All three event claims require a subscription. Only remember a positive
	// result: pick up the first subscription on the next tick without adding
	// a query to every tick on deployments that use events.
	seenSubscription := false
	run := func(now time.Time) {
		now = dbtime.Time(now)
		w.runAutomationWork(ctx, schedule, now)
		if !seenSubscription {
			//nolint:gocritic // The worker checks for subscriptions across all owners.
			exists, err := w.server.db.HasChatAutomationMCPSubscriptions(dbauthz.AsChatd(ctx))
			if err == nil && !exists {
				return
			}
			// On error, run the normal claims and retry the check next tick.
			seenSubscription = exists && err == nil
		}
		for _, kind := range eventWork {
			w.runAutomationWork(ctx, kind, now)
		}
	}
	if startup.HasAutomations {
		run(w.opts.Clock.Now("chatworker", "automations"))
	}

	ticker := w.opts.Clock.NewTicker(automationTickInterval, "chatworker", "automations")
	defer ticker.Stop("chatworker", "automations")
	for {
		select {
		case now := <-ticker.C:
			run(now)
		case <-ctx.Done():
			return
		}
	}
}

// runAutomationWork keeps a panic in one kind of work from stopping the
// loop and the other kinds.
func (w *chatWorker) runAutomationWork(ctx context.Context, kind automationWork, now time.Time) {
	defer func() {
		if recovered := recover(); recovered != nil {
			w.opts.Logger.Error(ctx, "chat automation work panicked",
				slog.F("work", kind.name),
				slog.F("panic", recovered),
			)
		}
	}()
	kind.tick(ctx, now)
}
