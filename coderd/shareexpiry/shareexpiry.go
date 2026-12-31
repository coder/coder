// Package shareexpiry removes workspace share entries whose end time has
// passed.
//
// Access does not depend on this job. The permission check and the
// workspace list filter already ignore an ended entry. The job exists to
// record that the share ended: it removes the entry, writes an audit entry
// and counts it.
package shareexpiry

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/quartz"
)

// Interval is how often the cleaner looks for ended entries.
const Interval = time.Minute

// RequestTimeout is how long an access request waits for an answer before
// the cleaner closes it.
const RequestTimeout = 24 * time.Hour

// CauseExpired is the cause recorded for an entry that reached its end
// time.
const CauseExpired = "expired"

// CauseWorkspaceDeleted is the cause of an end that came from the deletion
// of the workspace.
const CauseWorkspaceDeleted = "workspace_deleted"

// AuditFields is what an audit entry about workspace access carries in its
// additional fields, under the key "workspace_access".
type AuditFields struct {
	// Event is one of the Event constants.
	Event string `json:"event"`
	// Cause says why, where an event can have more than one reason.
	Cause string `json:"cause,omitempty"`
	// UserID is the user whose access the event is about.
	UserID    uuid.UUID `json:"user_id"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	// RequestID is set when the event belongs to an access request.
	RequestID       uuid.UUID `json:"request_id,omitzero"`
	Reason          string    `json:"reason,omitempty"`
	DurationSeconds int64     `json:"duration_seconds,omitempty"`
}

// The events an audit entry about workspace access can name.
const (
	EventRequested  = "requested"
	EventAccepted   = "accepted"
	EventDeclined   = "declined"
	EventWithdrawn  = "withdrawn"
	EventTimedOut   = "timed_out"
	EventShareEnded = "share_ended"
	// EventWorkspaceDeleted closes a request that was still waiting when
	// its workspace was deleted.
	EventWorkspaceDeleted = "workspace_deleted"
)

// MarshalAuditFields wraps the fields the way audit entries store them.
func MarshalAuditFields(fields AuditFields) json.RawMessage {
	raw, err := json.Marshal(map[string]AuditFields{"workspace_access": fields})
	if err != nil {
		return json.RawMessage("{}")
	}
	return raw
}

// Result is what one pass did.
type Result struct {
	// Skipped is true when another replica held the lock, so this pass did
	// nothing.
	Skipped      bool
	SharesEnded  int
	TimedSharing int64
	// RequestsTimedOut counts the access requests that nobody answered in
	// time.
	RequestsTimedOut int
	// RequestsClosedByDeletion counts the open requests, waiting or with
	// access running, whose workspace was deleted.
	RequestsClosedByDeletion int
}

type Option func(*Cleaner)

// WithClock overrides the clock of the cleaner. Defaults to
// quartz.NewReal().
func WithClock(clk quartz.Clock) Option {
	return func(c *Cleaner) { c.clk = clk }
}

// Cleaner removes ended share entries. Call Start to run it every
// Interval, or RunOnce to run one pass.
type Cleaner struct {
	db      database.Store
	logger  slog.Logger
	auditor *atomic.Pointer[audit.Auditor]
	clk     quartz.Clock

	cancel context.CancelFunc
	closed chan struct{}

	passDuration *prometheus.HistogramVec
	sharesEnded  *prometheus.CounterVec
	lateness     prometheus.Histogram
	timedShares  prometheus.Gauge
	timedOut     prometheus.Counter
	enqueuer     notifications.Enqueuer
}

// WithEnqueuer makes the cleaner tell a requester when their request got
// no answer. Without it the cleaner sends nothing.
func WithEnqueuer(enqueuer notifications.Enqueuer) Option {
	return func(c *Cleaner) {
		c.enqueuer = enqueuer
	}
}

// New creates a cleaner. It does nothing until Start or RunOnce.
func New(logger slog.Logger, db database.Store, auditor *atomic.Pointer[audit.Auditor], reg prometheus.Registerer, opts ...Option) *Cleaner {
	c := &Cleaner{
		db:      db,
		logger:  logger,
		auditor: auditor,
		clk:     quartz.NewReal(),
		passDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "workspace_share_expiry",
			Name:      "pass_duration_seconds",
			Help:      "Duration of each pass that removes ended workspace shares, in seconds.",
			Buckets:   []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60},
		}, []string{"success"}),
		sharesEnded: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "workspace_share_expiry",
			Name:      "shares_ended_total",
			Help:      "Total number of workspace shares removed because they ended, by cause.",
		}, []string{"cause"}),
		lateness: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "workspace_share_expiry",
			Name:      "removal_delay_seconds",
			Help:      "Time between a workspace share's end time and its removal, in seconds.",
			Buckets:   []float64{1, 5, 15, 30, 60, 120, 300, 900, 3600},
		}),
		timedShares: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "coderd",
			Subsystem: "workspace_share_expiry",
			Name:      "timed_shares",
			Help:      "Number of workspace shares that have an end time, as of the last pass.",
		}),
		timedOut: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "workspace_share_expiry",
			Name:      "requests_timed_out_total",
			Help:      "Total number of workspace access requests closed because nobody answered them in time.",
		}),
		enqueuer: notifications.NewNoopEnqueuer(),
	}
	for _, opt := range opts {
		opt(c)
	}
	if reg != nil {
		reg.MustRegister(c.passDuration, c.sharesEnded, c.lateness, c.timedShares, c.timedOut)
	}
	return c
}

// Start runs a pass now and then one every Interval, until Close.
func (c *Cleaner) Start(ctx context.Context) {
	ctx, c.cancel = context.WithCancel(ctx)
	c.closed = make(chan struct{})
	ticker := c.clk.NewTicker(Interval)
	go func() {
		defer close(c.closed)
		defer ticker.Stop()
		for {
			if _, err := c.RunOnce(ctx); err != nil && ctx.Err() == nil {
				c.logger.Error(ctx, "remove ended workspace shares", slog.Error(err))
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// Close stops the loop Start began and waits for it.
func (c *Cleaner) Close() error {
	if c.cancel == nil {
		return nil
	}
	c.cancel()
	<-c.closed
	return nil
}

type endedShare struct {
	workspace database.WorkspaceTable
	before    database.WorkspaceTable
	userID    uuid.UUID
	expiresAt time.Time
	// requestID is set when the entry came from an accepted request.
	requestID uuid.UUID
}

// RunOnce runs one pass. Two replicas can call it at the same time: the
// one that does not get the lock skips its pass.
func (c *Cleaner) RunOnce(ctx context.Context) (Result, error) {
	//nolint:gocritic // The cleaner acts for no user. It needs to read every workspace and change its share list.
	ctx = dbauthz.AsWorkspaceShareExpiry(ctx)
	start := c.clk.Now()
	now := dbtime.Time(start).UTC()

	var (
		result   Result
		ended    []endedShare
		timedOut []database.WorkspaceAccessRequest
		deleted  []database.WorkspaceAccessRequest
	)
	err := c.db.InTx(func(tx database.Store) error {
		ok, err := tx.TryAcquireLock(ctx, database.LockIDWorkspaceShareExpiry)
		if err != nil {
			return xerrors.Errorf("acquire lock: %w", err)
		}
		if !ok {
			result.Skipped = true
			return nil
		}

		workspaces, err := tx.GetWorkspacesWithEndedShares(ctx, now)
		if err != nil {
			return xerrors.Errorf("get workspaces with ended shares: %w", err)
		}
		for _, workspace := range workspaces {
			before := workspace
			before.UserACL = make(database.WorkspaceACL, len(workspace.UserACL))
			for id, entry := range workspace.UserACL {
				before.UserACL[id] = entry
			}
			var endedUsers []uuid.UUID
			for id, entry := range before.UserACL {
				if !entry.Ended(now) {
					continue
				}
				delete(workspace.UserACL, id)
				userID, err := uuid.Parse(id)
				if err != nil {
					c.logger.Warn(ctx, "ended share entry has an invalid user id", slog.F("workspace_id", workspace.ID), slog.Error(err))
				} else {
					endedUsers = append(endedUsers, userID)
				}
				ended = append(ended, endedShare{workspace: workspace, before: before, userID: userID, expiresAt: entry.ExpiresAt})
			}
			err = tx.UpdateWorkspaceACLByID(ctx, database.UpdateWorkspaceACLByIDParams{
				ID:       workspace.ID,
				UserACL:  workspace.UserACL,
				GroupACL: workspace.GroupACL,
			})
			if err != nil {
				return xerrors.Errorf("update share list of workspace %s: %w", workspace.ID, err)
			}
			if len(endedUsers) == 0 {
				continue
			}
			// An entry that came from an accepted request is found by its
			// workspace and user. The entry itself does not name the request.
			endedRequests, err := tx.EndWorkspaceAccessRequestShares(ctx, database.EndWorkspaceAccessRequestSharesParams{
				WorkspaceID:   workspace.ID,
				AllRequesters: false,
				RequesterIds:  endedUsers,
				EndedAt:       sql.NullTime{Time: now, Valid: true},
				Cause:         database.NullWorkspaceShareEndCause{WorkspaceShareEndCause: database.WorkspaceShareEndCauseExpired, Valid: true},
			})
			if err != nil {
				return xerrors.Errorf("end requested shares of workspace %s: %w", workspace.ID, err)
			}
			for _, request := range endedRequests {
				for i := range ended {
					if ended[i].workspace.ID == request.WorkspaceID && ended[i].userID == request.RequesterID {
						ended[i].requestID = request.ID
					}
				}
			}
		}

		// A deleted workspace is skipped above, so its open requests are
		// closed here. This runs before the timeout, so a request is closed
		// for the reason that came first.
		deleted, err = tx.CloseWorkspaceAccessRequestsOfDeletedWorkspaces(ctx, now)
		if err != nil {
			return xerrors.Errorf("close access requests of deleted workspaces: %w", err)
		}

		timedOut, err = tx.TimeOutWorkspaceAccessRequests(ctx, database.TimeOutWorkspaceAccessRequestsParams{
			Now:           sql.NullTime{Time: now, Valid: true},
			CreatedBefore: now.Add(-RequestTimeout),
		})
		if err != nil {
			return xerrors.Errorf("time out access requests: %w", err)
		}

		result.TimedSharing, err = tx.CountWorkspaceTimedShares(ctx)
		if err != nil {
			return xerrors.Errorf("count timed shares: %w", err)
		}
		return nil
	}, nil)
	if err != nil {
		c.passDuration.WithLabelValues("false").Observe(c.clk.Since(start).Seconds())
		return Result{}, err
	}
	if result.Skipped {
		return result, nil
	}

	// The audit entries are written after the transaction, so a share is
	// never reported as ended when its removal was rolled back.
	for _, share := range ended {
		c.record(ctx, share, now)
	}
	for _, request := range timedOut {
		c.recordTimedOut(ctx, request, now)
	}
	for _, request := range deleted {
		c.recordWorkspaceDeleted(ctx, request, now)
	}
	result.SharesEnded = len(ended)
	result.RequestsTimedOut = len(timedOut)
	result.RequestsClosedByDeletion = len(deleted)
	c.timedShares.Set(float64(result.TimedSharing))
	c.passDuration.WithLabelValues("true").Observe(c.clk.Since(start).Seconds())
	return result, nil
}

func (c *Cleaner) record(ctx context.Context, share endedShare, now time.Time) {
	c.sharesEnded.WithLabelValues(CauseExpired).Inc()
	c.lateness.Observe(now.Sub(share.expiresAt).Seconds())
	c.logger.Info(ctx, "workspace share ended",
		slog.F("workspace_id", share.workspace.ID),
		slog.F("organization_id", share.workspace.OrganizationID),
		slog.F("workspace_owner_id", share.workspace.OwnerID),
		slog.F("user_id", share.userID),
		slog.F("cause", CauseExpired),
		slog.F("expires_at", share.expiresAt),
		slog.F("removal_delay", now.Sub(share.expiresAt).String()),
		// The request logger already uses request_id for the HTTP request.
		slog.F("access_request_id", share.requestID),
	)
	audit.BackgroundAudit(ctx, &audit.BackgroundAuditParams[database.WorkspaceTable]{
		Audit:          *c.auditor.Load(),
		Log:            c.logger,
		UserID:         uuid.Nil,
		Time:           now,
		Status:         http.StatusOK,
		Action:         database.AuditActionWrite,
		OrganizationID: share.workspace.OrganizationID,
		AdditionalFields: MarshalAuditFields(AuditFields{
			Event:     EventShareEnded,
			Cause:     CauseExpired,
			UserID:    share.userID,
			ExpiresAt: share.expiresAt,
			RequestID: share.requestID,
		}),
		Old: share.before,
		New: share.workspace,
	})
}

// recordWorkspaceDeleted records the close of a request whose workspace was
// deleted. A request that was accepted had access running, so its entry is
// a share that ended. Nobody is notified.
func (c *Cleaner) recordWorkspaceDeleted(ctx context.Context, request database.WorkspaceAccessRequest, now time.Time) {
	fields := AuditFields{
		Event:     EventWorkspaceDeleted,
		UserID:    request.RequesterID,
		RequestID: request.ID,
	}
	if request.Status == database.WorkspaceAccessRequestStatusAccepted {
		fields.Event = EventShareEnded
		fields.Cause = CauseWorkspaceDeleted
		fields.ExpiresAt = request.ShareExpiresAt.Time
		c.sharesEnded.WithLabelValues(CauseWorkspaceDeleted).Inc()
	}
	c.logger.Info(ctx, "workspace access request closed, its workspace was deleted",
		slog.F("access_request_id", request.ID),
		slog.F("workspace_id", request.WorkspaceID),
		slog.F("organization_id", request.OrganizationID),
		slog.F("requester_id", request.RequesterID),
		slog.F("event", fields.Event),
	)
	workspace, err := c.db.GetWorkspaceByID(ctx, request.WorkspaceID)
	if err != nil {
		c.logger.Warn(ctx, "read the deleted workspace of an access request", slog.F("access_request_id", request.ID), slog.Error(err))
		return
	}
	audit.BackgroundAudit(ctx, &audit.BackgroundAuditParams[database.WorkspaceTable]{
		Audit:            *c.auditor.Load(),
		Log:              c.logger,
		UserID:           uuid.Nil,
		Time:             now,
		Status:           http.StatusOK,
		Action:           database.AuditActionWrite,
		OrganizationID:   workspace.OrganizationID,
		AdditionalFields: MarshalAuditFields(fields),
		Old:              workspace.WorkspaceTable(),
		New:              workspace.WorkspaceTable(),
	})
}

func (c *Cleaner) recordTimedOut(ctx context.Context, request database.WorkspaceAccessRequest, now time.Time) {
	c.timedOut.Inc()
	c.logger.Info(ctx, "workspace access request timed out",
		slog.F("access_request_id", request.ID),
		slog.F("workspace_id", request.WorkspaceID),
		slog.F("organization_id", request.OrganizationID),
		slog.F("requester_id", request.RequesterID),
		slog.F("created_at", request.CreatedAt),
	)
	workspace, err := c.db.GetWorkspaceByID(ctx, request.WorkspaceID)
	if err != nil {
		c.logger.Warn(ctx, "read the workspace of a timed out access request", slog.F("access_request_id", request.ID), slog.Error(err))
		return
	}
	audit.BackgroundAudit(ctx, &audit.BackgroundAuditParams[database.WorkspaceTable]{
		Audit:          *c.auditor.Load(),
		Log:            c.logger,
		UserID:         uuid.Nil,
		Time:           now,
		Status:         http.StatusOK,
		Action:         database.AuditActionWrite,
		OrganizationID: workspace.OrganizationID,
		AdditionalFields: MarshalAuditFields(AuditFields{
			Event:     EventTimedOut,
			UserID:    request.RequesterID,
			RequestID: request.ID,
		}),
		Old: workspace.WorkspaceTable(),
		New: workspace.WorkspaceTable(),
	})
	//nolint:gocritic // Only the notifier may create notification messages.
	_, err = c.enqueuer.Enqueue(dbauthz.AsNotifier(ctx), request.RequesterID, notifications.TemplateWorkspaceAccessRequestTimedOut,
		map[string]string{
			"workspace":       workspace.Name,
			"workspace_owner": workspace.OwnerUsername,
		},
		"workspace-share-expiry",
		workspace.ID, workspace.OwnerID, workspace.OrganizationID,
	)
	if err != nil {
		c.logger.Warn(ctx, "notify the requester of a timed out access request", slog.F("access_request_id", request.ID), slog.Error(err))
	}
}
