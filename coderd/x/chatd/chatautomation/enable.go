package chatautomation

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/schedule/cron"
	"github.com/coder/coder/v2/codersdk"
)

// ErrUpdateForbidden means that the actor can read the automation and cannot
// update it.
var ErrUpdateForbidden = xerrors.New("not allowed to update the chat automation")

// Update edits an automation atomically and returns both versions for audit.
// Enabling resumes at the next occurrence. Webhook unsubscribe happens only
// after the change commits.
func Update(ctx context.Context, db database.Store, organizationID, id uuid.UUID, req codersdk.UpdateChatAutomationRequest, now time.Time, unsubscribe Unsubscriber) (before, after database.ChatAutomation, err error) {
	return updateAutomation(ctx, db, organizationID, id, req, now, unsubscribe, uuid.Nil)
}

func updateAutomation(ctx context.Context, db database.Store, organizationID, id uuid.UUID, req codersdk.UpdateChatAutomationRequest, now time.Time, unsubscribe Unsubscriber, fromChat uuid.UUID) (before, after database.ChatAutomation, err error) {
	var (
		webhook database.ChatAutomationMCPSubscription
		found   bool
	)
	err = db.InTx(func(tx database.Store) error {
		// A new target's foreign key takes a chat row lock. Match the run
		// path's lock order so a simultaneous run cannot deadlock the edit.
		if req.TargetChatID != nil {
			if _, err := tx.GetChatByIDForUpdate(ctx, *req.TargetChatID); err != nil {
				if httpapi.Is404Error(err) {
					return ErrTargetChatForbidden
				}
				return xerrors.Errorf("lock target chat: %w", err)
			}
		}
		if err := tx.AcquireLock(ctx, LockID(id)); err != nil {
			return xerrors.Errorf("lock chat automation: %w", err)
		}
		before, err = tx.GetChatAutomationByID(ctx, id)
		if err != nil {
			return err
		}
		if before.OrganizationID != organizationID || (fromChat != uuid.Nil && before.TargetChatID.UUID != fromChat) {
			return sql.ErrNoRows
		}
		after = before
		if req != (codersdk.UpdateChatAutomationRequest{Enabled: req.Enabled}) {
			after, err = updateSettings(ctx, tx, before, req, now)
			if err != nil {
				return err
			}
		}
		if req.Enabled == nil {
			return nil
		}
		var next sql.NullTime
		if *req.Enabled {
			next = NextRunAt(after, now)
		}
		after, err = tx.UpdateChatAutomationEnabled(ctx, database.UpdateChatAutomationEnabledParams{
			ID:                id,
			Enabled:           *req.Enabled,
			ScheduleNextRunAt: next,
			UpdatedAt:         now,
		})
		if dbauthz.IsNotAuthorizedError(err) {
			return ErrUpdateForbidden
		}
		if err != nil {
			return xerrors.Errorf("update chat automation: %w", err)
		}
		if before.Enabled == *req.Enabled {
			return nil
		}
		webhook, found, err = webhookSubscription(ctx, tx, after)
		if err != nil || !found || !after.Enabled {
			return err
		}
		return tx.SetChatAutomationWebhookRenewAt(ctx, database.SetChatAutomationWebhookRenewAtParams{AutomationID: id, RenewAt: now, Now: now})
	}, nil)
	if err == nil && found && !after.Enabled && unsubscribe != nil {
		unsubscribe(ctx, after.OwnerID, webhook)
	}
	return before, after, err
}

// NextRunAt returns the first occurrence of the automation's schedule after
// now. It is NULL when the schedule has no later occurrence or this host
// cannot parse it.
func NextRunAt(a database.ChatAutomation, now time.Time) sql.NullTime {
	sched, err := cron.Standard(a.ScheduleCron.String, a.ScheduleTimeZone.String)
	if err != nil {
		return sql.NullTime{}
	}
	next := sched.Next(now)
	return sql.NullTime{Time: next, Valid: !next.IsZero()}
}

// updateSettings runs under the automation lock. Unchanged targets may no
// longer be available, so only validate references when replacing a target.
func updateSettings(ctx context.Context, tx database.Store, before database.ChatAutomation, req codersdk.UpdateChatAutomationRequest, now time.Time) (database.ChatAutomation, error) {
	actor, err := actorID(ctx)
	if err != nil {
		return database.ChatAutomation{}, err
	}
	if actor != before.OwnerID {
		return database.ChatAutomation{}, ErrUpdateForbidden
	}
	arg := database.UpdateChatAutomationSettingsParams{
		ID:                   before.ID,
		UpdatedAt:            now,
		Name:                 before.Name,
		Prompt:               before.Prompt,
		ReplaceTarget:        false,
		TargetMode:           before.TargetMode,
		TargetChatID:         uuid.NullUUID{},
		NewChatModelConfigID: uuid.NullUUID{},
		ProjectID:            uuid.NullUUID{},
		ScheduleCron:         before.ScheduleCron,
		ScheduleTimeZone:     before.ScheduleTimeZone,
		ScheduleNextRunAt:    sql.NullTime{},
	}
	if req.Name != nil {
		arg.Name = strings.TrimSpace(*req.Name)
	}
	if req.Prompt != nil {
		arg.Prompt = *req.Prompt
	}
	v := validateNameAndPrompt(arg.Name, arg.Prompt)
	if req.ScheduleCron != nil || req.ScheduleTimeZone != nil {
		if before.Kind != database.ChatAutomationKindSchedule {
			v.add("schedule_cron", "An event automation cannot have a schedule.")
		} else {
			expression := before.ScheduleCron.String
			if req.ScheduleCron != nil {
				expression = *req.ScheduleCron
			}
			if req.ScheduleTimeZone != nil {
				arg.ScheduleTimeZone.String = *req.ScheduleTimeZone
			}
			sched, rejected := validateSchedule(expression, arg.ScheduleTimeZone.String)
			v = append(v, rejected...)
			if sched != nil {
				arg.ScheduleCron.String = sched.Cron()
				if before.Enabled {
					arg.ScheduleNextRunAt = sql.NullTime{Time: sched.Next(now), Valid: true}
				}
			}
		}
	}
	if req.TargetMode != nil || req.TargetChatID != nil || req.NewChatModelConfigID != nil || req.ProjectID != nil {
		switch {
		case before.Kind != database.ChatAutomationKindSchedule:
			v.add("target_mode", "An event automation must keep its original chat.")
		case req.TargetMode == nil:
			v.add("target_mode", "Required when replacing the target.")
		default:
			target := codersdk.CreateChatAutomationRequest{
				TargetMode: *req.TargetMode, TargetChatID: req.TargetChatID,
				NewChatModelConfigID: req.NewChatModelConfigID, ProjectID: req.ProjectID,
			}
			v = append(v, validateTarget(target)...)
			if len(v) == 0 {
				v, err = checkReferences(ctx, tx, before.OrganizationID, actor, target)
				if err != nil {
					return database.ChatAutomation{}, err
				}
			}
			arg.ReplaceTarget = true
			arg.TargetMode = database.ChatAutomationTargetMode(*req.TargetMode)
			arg.TargetChatID = nullUUID(req.TargetChatID)
			arg.NewChatModelConfigID = nullUUID(req.NewChatModelConfigID)
			arg.ProjectID = nullUUID(req.ProjectID)
		}
	}
	if len(v) > 0 {
		return database.ChatAutomation{}, &InvalidRequestError{Validations: v}
	}
	after, err := tx.UpdateChatAutomationSettings(ctx, arg)
	switch {
	case dbauthz.IsNotAuthorizedError(err):
		return database.ChatAutomation{}, ErrUpdateForbidden
	case errors.Is(err, sql.ErrNoRows), database.IsForeignKeyViolation(err):
		return database.ChatAutomation{}, ErrReferenceUnavailable
	case err != nil:
		return database.ChatAutomation{}, xerrors.Errorf("update chat automation settings: %w", err)
	}
	return after, nil
}
