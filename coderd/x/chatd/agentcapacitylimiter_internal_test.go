package chatd

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/testutil"
)

type admissionFixture struct {
	db          database.Store
	ps          pubsub.Pubsub
	owner       database.User
	org         database.Organization
	modelConfig database.ChatModelConfig
}

func newAdmissionFixture(t *testing.T) admissionFixture {
	t.Helper()
	db, ps := dbtestutil.NewDB(t)
	owner := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	modelConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})
	return admissionFixture{db: db, ps: ps, owner: owner, org: org, modelConfig: modelConfig}
}

func (f admissionFixture) chat(t *testing.T, seed database.Chat) database.Chat {
	t.Helper()
	seed.OwnerID = f.owner.ID
	seed.OrganizationID = f.org.ID
	seed.LastModelConfigID = f.modelConfig.ID
	if seed.Status == "" {
		seed.Status = database.ChatStatusRunning
	}
	return dbgen.Chat(t, f.db, seed)
}

func (f admissionFixture) occupy(t *testing.T, chatID uuid.UUID) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	machine := chatstate.NewChatMachine(f.db, f.ps, chatID)
	_, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()})
		return err
	})
	require.NoError(t, err)
}

func (f admissionFixture) occupiedRoot(t *testing.T) database.Chat {
	t.Helper()
	chat := f.chat(t, database.Chat{})
	f.occupy(t, chat.ID)
	return chat
}

func (f admissionFixture) subagent(t *testing.T, root database.Chat) database.Chat {
	t.Helper()
	return f.chat(t, database.Chat{
		ParentChatID: uuid.NullUUID{UUID: root.ID, Valid: true},
		RootChatID:   uuid.NullUUID{UUID: root.ID, Valid: true},
	})
}

func (f admissionFixture) occupiedSubagent(t *testing.T, root database.Chat) database.Chat {
	t.Helper()
	chat := f.subagent(t, root)
	f.occupy(t, chat.ID)
	return chat
}

func testAdmission() *agentCapacityLimiter {
	a := newAgentCapacityLimiter(nil, 30)
	a.rootCapacity = 2
	a.subagentCapacity = 2
	return a
}

func TestAdmission_PoolCaps(t *testing.T) {
	t.Parallel()

	admit := func(t *testing.T, a *agentCapacityLimiter, db database.Store, chat database.Chat) bool {
		t.Helper()
		admitted, err := a.Admit(testutil.Context(t, testutil.WaitLong), db, chat)
		require.NoError(t, err)
		return admitted
	}

	t.Run("RootPoolCap", func(t *testing.T) {
		t.Parallel()
		f, a := newAdmissionFixture(t), testAdmission()
		root := f.occupiedRoot(t)
		f.occupiedRoot(t)
		require.False(t, admit(t, a, f.db, f.chat(t, database.Chat{})), "third root must be refused at capacity 2")
		require.True(t, admit(t, a, f.db, f.subagent(t, root)))
	})

	t.Run("SubagentPoolCap", func(t *testing.T) {
		t.Parallel()
		f, a := newAdmissionFixture(t), testAdmission()
		root := f.occupiedRoot(t)
		f.occupiedSubagent(t, root)
		f.occupiedSubagent(t, root)
		require.False(t, admit(t, a, f.db, f.subagent(t, root)), "third subagent must be refused at capacity 2")
		require.True(t, admit(t, a, f.db, f.chat(t, database.Chat{})), "a full subagent pool must not refuse roots")
	})

	for _, tc := range []struct {
		name   string
		status database.ChatStatus
		msg    string
	}{
		{
			// Finishing the interruption can promote a queued message into a
			// running turn under the same ownership, so acquisition holds a slot.
			name:   "InterruptingRequiresCapacity",
			status: database.ChatStatusInterrupting,
			msg:    "interrupting chats must be refused at capacity",
		},
		{
			// Resolving the action returns the chat to running under the same
			// ownership, so acquisition holds a slot.
			name:   "RequiresActionRequiresCapacity",
			status: database.ChatStatusRequiresAction,
			msg:    "requires_action chats must be refused at capacity",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, a := newAdmissionFixture(t), testAdmission()
			f.occupiedRoot(t)
			f.occupiedRoot(t)
			require.False(t, admit(t, a, f.db, f.chat(t, database.Chat{Status: tc.status})), tc.msg)
		})
	}

	t.Run("TakeoverOfCountedChatIsCapacityNeutral", func(t *testing.T) {
		t.Parallel()
		f, a := newAdmissionFixture(t), testAdmission()
		counted := f.occupiedRoot(t)
		f.occupiedRoot(t)
		chat, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitLong), counted.ID)
		require.NoError(t, err)
		require.True(t, admit(t, a, f.db, chat), "an already-counted chat must re-admit for takeover at full capacity")
	})

	t.Run("StaleHeartbeatsFreeSlots", func(t *testing.T) {
		t.Parallel()
		f, a := newAdmissionFixture(t), testAdmission()
		f.occupiedRoot(t)
		f.occupiedRoot(t)
		// A zero staleness window makes every heartbeat stale.
		a.staleSeconds = 0
		require.True(t, admit(t, a, f.db, f.chat(t, database.Chat{})))
	})
}

// The single transaction verifies that the admission lock covers the
// ownership write.
func TestAdmission_ConcurrentAdmitNeverOverAdmits(t *testing.T) {
	t.Parallel()
	f := newAdmissionFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	a := testAdmission()

	const attempts = 8
	chats := make([]database.Chat, attempts)
	for i := range chats {
		chats[i] = f.chat(t, database.Chat{})
	}

	errRefused := xerrors.New("refused")
	var (
		admitted   atomic.Int64
		unexpected atomic.Int64
		wg         sync.WaitGroup
	)
	for _, chat := range chats {
		wg.Go(func() {
			machine := chatstate.NewChatMachine(f.db, f.ps, chat.ID)
			_, err := machine.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
				ok, err := a.Admit(ctx, store, chat)
				if err != nil {
					return err
				}
				if !ok {
					return errRefused
				}
				_, err = tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()})
				return err
			})
			switch {
			case err == nil:
				admitted.Add(1)
			case errors.Is(err, errRefused):
			default:
				unexpected.Add(1)
			}
		})
	}
	wg.Wait()

	require.EqualValues(t, 0, unexpected.Load(), "admission attempts must not error")
	require.EqualValues(t, 2, admitted.Load(), "exactly rootCapacity chats must admit")
}

type staticAgentCapacityUnlock bool

func (u staticAgentCapacityUnlock) Unlocked() bool {
	return bool(u)
}

func TestAdmission_Limits(t *testing.T) {
	t.Parallel()

	t.Run("UnlockBypassesCaps", func(t *testing.T) {
		t.Parallel()
		a := newAgentCapacityLimiter(staticAgentCapacityUnlock(true), 30)

		admitted, err := a.Admit(t.Context(), nil, database.Chat{Status: database.ChatStatusRunning})
		require.NoError(t, err)
		require.True(t, admitted)

		_, capped := a.Limits()
		require.False(t, capped)
	})

	t.Run("ReportsCaps", func(t *testing.T) {
		t.Parallel()
		a := newAgentCapacityLimiter(nil, 30)

		limits, capped := a.Limits()
		require.True(t, capped)
		require.EqualValues(t, defaultMaxConcurrentRootAgents, limits.Root)
		require.EqualValues(t, defaultMaxConcurrentSubagents, limits.Subagent)
	})
}
