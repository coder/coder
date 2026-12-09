package dbcrypt_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/enterprise/dbcrypt"
	"github.com/coder/coder/v2/testutil"
)

// foundationBuildPayloads is the provisioner state, plan file, plan diff and
// outputs of a build, with their key IDs.
type foundationBuildPayloads = database.GetFoundationBuildPayloadsForUpdateRow

var (
	foundationState    = []byte(`{"version":4,"serial":1}`)
	foundationPlanFile = []byte("plan-file")
	foundationPlanDiff = sql.NullString{String: "Plan: 1 to add, 0 to change, 0 to destroy.", Valid: true}
	foundationOutputs  = []byte(`{"vpc_id":{"type":"string","sensitive":false,"value":"vpc-1"}}`)
)

// foundationSeed is a foundation with one version, ready for builds.
type foundationSeed struct {
	rawDB      database.Store
	userID     uuid.UUID
	foundation database.Foundation
	version    database.FoundationVersion
}

func seedFoundation(t *testing.T, rawDB database.Store) foundationSeed {
	t.Helper()

	org := dbgen.Organization(t, rawDB, database.Organization{})
	user := dbgen.User(t, rawDB, database.User{})
	file := dbgen.File(t, rawDB, database.File{CreatedBy: user.ID})
	foundation := dbgen.Foundation(t, rawDB, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
	version := dbgen.FoundationVersion(t, rawDB, database.FoundationVersion{
		FoundationID:   foundation.ID,
		OrganizationID: org.ID,
		FileID:         file.ID,
		CreatedBy:      user.ID,
	})
	return foundationSeed{rawDB: rawDB, userID: user.ID, foundation: foundation, version: version}
}

// build inserts a build of the foundation through store, with the payloads
// the seed holds.
func (s foundationSeed) build(t *testing.T, store database.Store, seed database.FoundationBuildTable) database.FoundationBuild {
	t.Helper()

	job := dbgen.ProvisionerJob(t, s.rawDB, nil, database.ProvisionerJob{
		OrganizationID: s.foundation.OrganizationID,
		InitiatorID:    s.userID,
		Type:           database.ProvisionerJobTypeFoundationBuild,
	})
	seed.FoundationID = s.foundation.ID
	seed.OrganizationID = s.foundation.OrganizationID
	seed.FoundationVersionID = s.version.ID
	seed.InitiatorID = s.userID
	seed.JobID = job.ID
	return dbgen.FoundationBuild(t, store, seed)
}

// storePlanResult stores a plan file and a plan diff on a Plan through store.
func storePlanResult(ctx context.Context, t *testing.T, store database.Store, id uuid.UUID, planFile []byte, planDiff sql.NullString) {
	t.Helper()

	rows, err := store.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
		ID:        id,
		PlanFile:  planFile,
		PlanDiff:  planDiff,
		UpdatedAt: dbtime.Now(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
}

// storeStateAndOutputs stores a state and outputs on an Apply through store.
// The build keeps the one it holds where the argument is empty.
func storeStateAndOutputs(ctx context.Context, t *testing.T, store database.Store, id uuid.UUID, state, outputs []byte) {
	t.Helper()

	rows, err := store.UpdateFoundationBuildStateAndOutputsByID(ctx, database.UpdateFoundationBuildStateAndOutputsByIDParams{
		ID:               id,
		ProvisionerState: state,
		Outputs:          outputs,
		UpdatedAt:        dbtime.Now(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
}

// readFoundationBuildPayloads reads the payloads of a build through store.
func readFoundationBuildPayloads(ctx context.Context, t *testing.T, store database.Store, id uuid.UUID) foundationBuildPayloads {
	t.Helper()

	state, err := store.GetFoundationBuildProvisionerStateByID(ctx, id)
	require.NoError(t, err)
	planFile, err := store.GetFoundationBuildPlanFileByID(ctx, id)
	require.NoError(t, err)
	planDiff, err := store.GetFoundationBuildPlanDiffByID(ctx, id)
	require.NoError(t, err)
	outputs, err := store.GetFoundationBuildOutputsByID(ctx, id)
	require.NoError(t, err)
	return foundationBuildPayloads{
		ID:                    id,
		ProvisionerState:      state.ProvisionerState,
		ProvisionerStateKeyID: state.ProvisionerStateKeyID,
		PlanFile:              planFile.PlanFile,
		PlanFileKeyID:         planFile.PlanFileKeyID,
		PlanDiff:              planDiff.PlanDiff,
		PlanDiffKeyID:         planDiff.PlanDiffKeyID,
		Outputs:               outputs.Outputs,
		OutputsKeyID:          outputs.OutputsKeyID,
	}
}

// requireEachPageFailsToDecrypt reads the builds that hold a payload with a
// key ID through store, one build to a page, and asserts that every page
// fails to decrypt. builds names the one payload each of those builds holds.
func requireEachPageFailsToDecrypt(ctx context.Context, t *testing.T, rawDB, store database.Store, builds map[uuid.UUID]string) {
	t.Helper()

	var (
		derr    *dbcrypt.DecryptFailedError
		afterID uuid.UUID
	)
	for range builds {
		page := database.GetFoundationBuildPayloadsForUpdateParams{AfterID: afterID, LimitCount: 1, MaxBytes: 1 << 20}
		// The raw store does not decrypt, so it tells which build the page
		// holds.
		rows, err := rawDB.GetFoundationBuildPayloadsForUpdate(ctx, page)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		afterID = rows[0].ID
		require.Contains(t, builds, afterID)

		_, err = store.GetFoundationBuildPayloadsForUpdate(ctx, page)
		require.ErrorAs(t, err, &derr, "page of the build that holds a %s", builds[afterID])
	}
}

// requireFoundationBuildEncrypted asserts that the build holds every payload
// of want encrypted with c, and no other payload.
func requireFoundationBuildEncrypted(ctx context.Context, t *testing.T, rawDB database.Store, c dbcrypt.Cipher, want foundationBuildPayloads) {
	t.Helper()

	raw := readFoundationBuildPayloads(ctx, t, rawDB, want.ID)
	// The plan diff is a text column, which holds its ciphertext as base64.
	var rawPlanDiff, wantPlanDiff []byte
	if raw.PlanDiff.Valid {
		var err error
		rawPlanDiff, err = base64.StdEncoding.DecodeString(raw.PlanDiff.String)
		require.NoError(t, err, "plan_diff: decode base64")
	}
	if want.PlanDiff.Valid {
		wantPlanDiff = []byte(want.PlanDiff.String)
	}
	columns := []struct {
		name  string
		raw   []byte
		keyID sql.NullString
		want  []byte
	}{
		{"provisioner_state", raw.ProvisionerState, raw.ProvisionerStateKeyID, want.ProvisionerState},
		{"plan_file", raw.PlanFile, raw.PlanFileKeyID, want.PlanFile},
		{"plan_diff", rawPlanDiff, raw.PlanDiffKeyID, wantPlanDiff},
		{"outputs", raw.Outputs, raw.OutputsKeyID, want.Outputs},
	}
	for _, column := range columns {
		if len(column.want) == 0 {
			require.Nil(t, column.raw, column.name)
			require.False(t, column.keyID.Valid, column.name)
			continue
		}
		require.Equal(t, sql.NullString{String: c.HexDigest(), Valid: true}, column.keyID, column.name)
		got, err := c.Decrypt(column.raw)
		require.NoError(t, err, "%s: decrypt with the cipher", column.name)
		require.Equal(t, column.want, got, column.name)
	}
}

// requireFoundationBuildKeyIDs asserts the key IDs of a build's provisioner
// state, plan file, plan diff and outputs, in that order. An empty string is
// NULL.
func requireFoundationBuildKeyIDs(ctx context.Context, t *testing.T, rawDB database.Store, id uuid.UUID, state, planFile, planDiff, outputs string) {
	t.Helper()

	raw := readFoundationBuildPayloads(ctx, t, rawDB, id)
	require.Equal(t,
		[]string{state, planFile, planDiff, outputs},
		[]string{raw.ProvisionerStateKeyID.String, raw.PlanFileKeyID.String, raw.PlanDiffKeyID.String, raw.OutputsKeyID.String},
	)
}

func TestFoundationBuilds(t *testing.T) {
	t.Parallel()

	t.Run("EncryptsAndDecrypts", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		rawDB, _ := dbtestutil.NewDB(t)
		cipher := newCipher(t)
		cryptDB, err := dbcrypt.New(ctx, rawDB, cipher)
		require.NoError(t, err)
		seed := seedFoundation(t, rawDB)

		plan := seed.build(t, cryptDB, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionPlan,
			ProvisionerState: foundationState,
			PlanFile:         foundationPlanFile,
			PlanDiff:         foundationPlanDiff,
		})
		apply := seed.build(t, cryptDB, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationState,
			Outputs:          foundationOutputs,
		})

		wantPlan := foundationBuildPayloads{ID: plan.ID, ProvisionerState: foundationState, PlanFile: foundationPlanFile, PlanDiff: foundationPlanDiff}
		wantApply := foundationBuildPayloads{ID: apply.ID, ProvisionerState: foundationState, Outputs: foundationOutputs}
		requireFoundationBuildEncrypted(ctx, t, rawDB, cipher, wantPlan)
		requireFoundationBuildEncrypted(ctx, t, rawDB, cipher, wantApply)

		keyID := sql.NullString{String: cipher.HexDigest(), Valid: true}
		wantPlan.ProvisionerStateKeyID, wantPlan.PlanFileKeyID, wantPlan.PlanDiffKeyID = keyID, keyID, keyID
		wantApply.ProvisionerStateKeyID, wantApply.OutputsKeyID = keyID, keyID
		require.Equal(t, wantPlan, readFoundationBuildPayloads(ctx, t, cryptDB, plan.ID))
		require.Equal(t, wantApply, readFoundationBuildPayloads(ctx, t, cryptDB, apply.ID))
		page, err := cryptDB.GetFoundationBuildPayloadsForUpdate(ctx, database.GetFoundationBuildPayloadsForUpdateParams{LimitCount: 10, MaxBytes: 1 << 20})
		require.NoError(t, err)
		require.ElementsMatch(t, []foundationBuildPayloads{wantPlan, wantApply}, page)
	})

	t.Run("NoCipher", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		rawDB, _ := dbtestutil.NewDB(t)
		cryptDB, err := dbcrypt.New(ctx, rawDB)
		require.NoError(t, err)
		seed := seedFoundation(t, rawDB)

		plan := seed.build(t, cryptDB, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionPlan,
			ProvisionerState: foundationState,
			PlanFile:         foundationPlanFile,
			PlanDiff:         foundationPlanDiff,
		})
		apply := seed.build(t, cryptDB, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationState,
			Outputs:          foundationOutputs,
		})

		wantPlan := foundationBuildPayloads{ID: plan.ID, ProvisionerState: foundationState, PlanFile: foundationPlanFile, PlanDiff: foundationPlanDiff}
		require.Equal(t, wantPlan, readFoundationBuildPayloads(ctx, t, rawDB, plan.ID))
		require.Equal(t, wantPlan, readFoundationBuildPayloads(ctx, t, cryptDB, plan.ID))
		wantApply := foundationBuildPayloads{ID: apply.ID, ProvisionerState: foundationState, Outputs: foundationOutputs}
		require.Equal(t, wantApply, readFoundationBuildPayloads(ctx, t, rawDB, apply.ID))
		require.Equal(t, wantApply, readFoundationBuildPayloads(ctx, t, cryptDB, apply.ID))
	})

	t.Run("EmptyStaysNull", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		rawDB, _ := dbtestutil.NewDB(t)
		cipher := newCipher(t)
		cryptDB, err := dbcrypt.New(ctx, rawDB, cipher)
		require.NoError(t, err)
		seed := seedFoundation(t, rawDB)
		empty := []byte{}

		plan := seed.build(t, cryptDB, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionPlan,
			ProvisionerState: empty,
		})
		requireFoundationBuildEncrypted(ctx, t, rawDB, cipher, foundationBuildPayloads{ID: plan.ID})
		storePlanResult(ctx, t, cryptDB, plan.ID, empty, sql.NullString{String: "", Valid: true})
		requireFoundationBuildEncrypted(ctx, t, rawDB, cipher, foundationBuildPayloads{ID: plan.ID})

		apply := seed.build(t, cryptDB, database.FoundationBuildTable{Action: database.FoundationBuildActionApply})
		storeStateAndOutputs(ctx, t, cryptDB, apply.ID, empty, empty)
		requireFoundationBuildEncrypted(ctx, t, rawDB, cipher, foundationBuildPayloads{ID: apply.ID})
		keyID := sql.NullString{String: cipher.HexDigest(), Valid: true}
		require.NoError(t, cryptDB.UpdateEncryptedFoundationBuildPayloads(ctx, database.UpdateEncryptedFoundationBuildPayloadsParams{
			ID:                    apply.ID,
			ProvisionerState:      empty,
			ProvisionerStateKeyID: keyID,
			PlanFile:              empty,
			PlanFileKeyID:         keyID,
			PlanDiff:              sql.NullString{String: "", Valid: true},
			PlanDiffKeyID:         keyID,
			Outputs:               empty,
			OutputsKeyID:          keyID,
		}))
		// None of these stores made a build the state build.
		summaries, err := cryptDB.GetFoundationSummariesByIDs(ctx, []uuid.UUID{seed.foundation.ID})
		require.NoError(t, err)
		require.Len(t, summaries, 1)
		require.False(t, summaries[0].StateBuildID.Valid)
		requireFoundationBuildEncrypted(ctx, t, rawDB, cipher, foundationBuildPayloads{ID: apply.ID})
	})

	t.Run("DecryptErr", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		rawDB, _ := dbtestutil.NewDB(t)
		cipher := newCipher(t)
		cryptDB, err := dbcrypt.New(ctx, rawDB, cipher)
		require.NoError(t, err)
		seed := seedFoundation(t, rawDB)

		// Stored through the raw store, so the values are not ciphertext.
		// Each build holds one of them, so each read fails on its own
		// payload.
		keyID := sql.NullString{String: cipher.HexDigest(), Valid: true}
		notCiphertext := testutil.MustRandString(t, 32)
		stored := []database.UpdateEncryptedFoundationBuildPayloadsParams{
			{ProvisionerState: []byte(notCiphertext), ProvisionerStateKeyID: keyID},
			{PlanFile: []byte(notCiphertext), PlanFileKeyID: keyID},
			{PlanDiff: sql.NullString{String: notCiphertext, Valid: true}, PlanDiffKeyID: keyID},
			{Outputs: []byte(notCiphertext), OutputsKeyID: keyID},
		}
		for i := range stored {
			stored[i].ID = seed.build(t, rawDB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}).ID
			require.NoError(t, rawDB.UpdateEncryptedFoundationBuildPayloads(ctx, stored[i]))
		}
		state, planFile, planDiff, outputs := stored[0].ID, stored[1].ID, stored[2].ID, stored[3].ID

		var derr *dbcrypt.DecryptFailedError
		_, err = cryptDB.GetFoundationBuildProvisionerStateByID(ctx, state)
		require.ErrorAs(t, err, &derr)
		_, err = cryptDB.GetFoundationBuildPlanFileByID(ctx, planFile)
		require.ErrorAs(t, err, &derr)
		_, err = cryptDB.GetFoundationBuildPlanDiffByID(ctx, planDiff)
		require.ErrorAs(t, err, &derr)
		_, err = cryptDB.GetFoundationBuildOutputsByID(ctx, outputs)
		require.ErrorAs(t, err, &derr)
		requireEachPageFailsToDecrypt(ctx, t, rawDB, cryptDB, map[uuid.UUID]string{
			state: "provisioner_state", planFile: "plan_file", planDiff: "plan_diff", outputs: "outputs",
		})
	})

	t.Run("KeyNotLoaded", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		rawDB, _ := dbtestutil.NewDB(t)
		cipherA, cipherB := newCipher(t), newCipher(t)
		// cryptDBA is built before cipher B has a key, so it holds cipher A
		// only.
		cryptDBA, err := dbcrypt.New(ctx, rawDB, cipherA)
		require.NoError(t, err)
		cryptDBB, err := dbcrypt.New(ctx, rawDB, cipherB, cipherA)
		require.NoError(t, err)
		seed := seedFoundation(t, rawDB)

		// Each build holds one payload, so each read fails on its own
		// payload.
		state := seed.build(t, cryptDBB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState}).ID
		planFile := seed.build(t, cryptDBB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, PlanFile: foundationPlanFile}).ID
		planDiff := seed.build(t, cryptDBB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, PlanDiff: foundationPlanDiff}).ID
		outputs := seed.build(t, cryptDBB, database.FoundationBuildTable{Action: database.FoundationBuildActionApply, Outputs: foundationOutputs}).ID

		var derr *dbcrypt.DecryptFailedError
		_, err = cryptDBA.GetFoundationBuildProvisionerStateByID(ctx, state)
		require.ErrorAs(t, err, &derr)
		_, err = cryptDBA.GetFoundationBuildPlanFileByID(ctx, planFile)
		require.ErrorAs(t, err, &derr)
		_, err = cryptDBA.GetFoundationBuildPlanDiffByID(ctx, planDiff)
		require.ErrorAs(t, err, &derr)
		_, err = cryptDBA.GetFoundationBuildOutputsByID(ctx, outputs)
		require.ErrorAs(t, err, &derr)
		requireEachPageFailsToDecrypt(ctx, t, rawDB, cryptDBA, map[uuid.UUID]string{
			state: "provisioner_state", planFile: "plan_file", planDiff: "plan_diff", outputs: "outputs",
		})
	})
}

// TestRotateFoundationBuilds covers the foundation_builds table.
func TestRotateFoundationBuilds(t *testing.T) {
	t.Parallel()
	f := newRotateFixture(t)
	seed := seedFoundation(t, f.rawDB)
	cryptDBB := f.registerCipher(t, f.cipherB)
	keyA, keyB := f.cipherA.HexDigest(), f.cipherB.HexDigest()

	var want []foundationBuildPayloads

	plan := seed.build(t, f.cryptDBA, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionPlan,
		ProvisionerState: foundationState,
		PlanFile:         foundationPlanFile,
		PlanDiff:         foundationPlanDiff,
	})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, plan.ID, keyA, keyA, keyA, "")
	want = append(want, foundationBuildPayloads{ID: plan.ID, ProvisionerState: foundationState, PlanFile: foundationPlanFile, PlanDiff: foundationPlanDiff})

	apply := seed.build(t, f.cryptDBA, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: foundationState,
		Outputs:          foundationOutputs,
	})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, apply.ID, keyA, "", "", keyA)
	want = append(want, foundationBuildPayloads{ID: apply.ID, ProvisionerState: foundationState, Outputs: foundationOutputs})

	// A build stored with no cipher is encrypted.
	plain := seed.build(t, f.rawDB, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: foundationState,
		Outputs:          foundationOutputs,
	})
	want = append(want, foundationBuildPayloads{ID: plain.ID, ProvisionerState: foundationState, Outputs: foundationOutputs})
	plainPlan := seed.build(t, f.rawDB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, PlanDiff: foundationPlanDiff})
	want = append(want, foundationBuildPayloads{ID: plainPlan.ID, PlanDiff: foundationPlanDiff})

	// Builds that hold one payload under cipher A and one under cipher B.
	stateUnderA := seed.build(t, f.cryptDBA, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState})
	storePlanResult(f.ctx, t, cryptDBB, stateUnderA.ID, foundationPlanFile, sql.NullString{})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, stateUnderA.ID, keyA, keyB, "", "")
	want = append(want, foundationBuildPayloads{ID: stateUnderA.ID, ProvisionerState: foundationState, PlanFile: foundationPlanFile})

	planFileUnderA := seed.build(t, cryptDBB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState})
	storePlanResult(f.ctx, t, f.cryptDBA, planFileUnderA.ID, foundationPlanFile, sql.NullString{})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, planFileUnderA.ID, keyB, keyA, "", "")
	want = append(want, foundationBuildPayloads{ID: planFileUnderA.ID, ProvisionerState: foundationState, PlanFile: foundationPlanFile})

	planDiffUnderA := seed.build(t, cryptDBB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState})
	storePlanResult(f.ctx, t, f.cryptDBA, planDiffUnderA.ID, nil, foundationPlanDiff)
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, planDiffUnderA.ID, keyB, "", keyA, "")
	want = append(want, foundationBuildPayloads{ID: planDiffUnderA.ID, ProvisionerState: foundationState, PlanDiff: foundationPlanDiff})

	outputsUnderA := seed.build(t, cryptDBB, database.FoundationBuildTable{Action: database.FoundationBuildActionApply, ProvisionerState: foundationState})
	storeStateAndOutputs(f.ctx, t, f.cryptDBA, outputsUnderA.ID, nil, foundationOutputs)
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, outputsUnderA.ID, keyB, "", "", keyA)
	want = append(want, foundationBuildPayloads{ID: outputsUnderA.ID, ProvisionerState: foundationState, Outputs: foundationOutputs})

	// With these, the builds do not fit in one page.
	for range 12 {
		build := seed.build(t, f.cryptDBA, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState})
		want = append(want, foundationBuildPayloads{ID: build.ID, ProvisionerState: foundationState})
	}

	destroy := seed.build(t, f.cryptDBA, database.FoundationBuildTable{Action: database.FoundationBuildActionDestroy, ProvisionerState: foundationState})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, destroy.ID, keyA, "", "", "")
	want = append(want, foundationBuildPayloads{ID: destroy.ID, ProvisionerState: foundationState})

	withoutPayload := seed.build(t, f.cryptDBA, database.FoundationBuildTable{Action: database.FoundationBuildActionApply})

	// A build already under cipher B is skipped, so its ciphertext is
	// unchanged.
	current := seed.build(t, cryptDBB, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: foundationState,
		Outputs:          foundationOutputs,
	})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, current.ID, keyB, "", "", keyB)
	currentBefore := readFoundationBuildPayloads(f.ctx, t, f.rawDB, current.ID)

	f.rotate(t)

	requireDBCryptKeyRevoked(f.ctx, t, f.rawDB, f.cipherA)
	for _, build := range want {
		requireFoundationBuildEncrypted(f.ctx, t, f.rawDB, f.cipherB, build)
	}
	requireFoundationBuildEncrypted(f.ctx, t, f.rawDB, f.cipherB, foundationBuildPayloads{ID: withoutPayload.ID})
	require.Equal(t, currentBefore, readFoundationBuildPayloads(f.ctx, t, f.rawDB, current.ID), "build under the primary cipher was rewritten")
}

// TestRotateFoundationBuildsPageDeleted covers a page whose builds are all
// deleted while Rotate waits for their row locks.
func TestRotateFoundationBuildsPageDeleted(t *testing.T) {
	t.Parallel()
	f := newRotateFixture(t)
	seed := seedFoundation(t, f.rawDB)

	// The builds get IDs that sort in this order. The first ten are a page,
	// and more than a page follows.
	const pageSize = 10
	ids := make([]uuid.UUID, 2*pageSize+2)
	for i := range ids {
		ids[i] = uuid.UUID{15: byte(i + 1)}
		seed.build(t, f.rawDB, database.FoundationBuildTable{
			ID:               ids[i],
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationState,
		})
	}

	// Another session deletes the first page and holds its row locks.
	tx, err := f.sqlDB.BeginTx(f.ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(f.ctx, `DELETE FROM foundation_builds WHERE id = ANY($1)`, pq.Array(ids[:pageSize]))
	require.NoError(t, err)

	rotateErr := make(chan error, 1)
	go func() {
		rotateErr <- dbcrypt.Rotate(f.ctx, testutil.Logger(t), f.sqlDB, []dbcrypt.Cipher{f.cipherB, f.cipherA})
	}()
	// The delete commits only after Rotate waits for the page's row locks.
	require.Eventually(t, func() bool {
		if len(rotateErr) > 0 {
			return true
		}
		var waiting bool
		err := f.sqlDB.QueryRowContext(f.ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%GetFoundationBuildPayloadsForUpdate%'
		)`).Scan(&waiting)
		return err == nil && waiting
	}, testutil.WaitShort, testutil.IntervalFast)
	require.NoError(t, tx.Commit())

	require.NoError(t, testutil.RequireReceive(f.ctx, t, rotateErr))
	for _, id := range ids[pageSize:] {
		requireFoundationBuildEncrypted(f.ctx, t, f.rawDB, f.cipherB, foundationBuildPayloads{ID: id, ProvisionerState: foundationState})
	}
}

// TestDecryptFoundationBuilds covers the foundation_builds table.
func TestDecryptFoundationBuilds(t *testing.T) {
	t.Parallel()
	f := newDecryptFixture(t)
	seed := seedFoundation(t, f.rawDB)
	keyA := f.cipherA.HexDigest()

	var want []foundationBuildPayloads

	plan := seed.build(t, f.cryptDBA, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionPlan,
		ProvisionerState: foundationState,
		PlanFile:         foundationPlanFile,
		PlanDiff:         foundationPlanDiff,
	})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, plan.ID, keyA, keyA, keyA, "")
	want = append(want, foundationBuildPayloads{ID: plan.ID, ProvisionerState: foundationState, PlanFile: foundationPlanFile, PlanDiff: foundationPlanDiff})

	// Builds that hold one payload under cipher A, and the others not
	// encrypted or not at all.
	stateOnly := seed.build(t, f.cryptDBA, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, stateOnly.ID, keyA, "", "", "")
	want = append(want, foundationBuildPayloads{ID: stateOnly.ID, ProvisionerState: foundationState})

	planFileOnly := seed.build(t, f.rawDB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState})
	storePlanResult(f.ctx, t, f.cryptDBA, planFileOnly.ID, foundationPlanFile, sql.NullString{})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, planFileOnly.ID, "", keyA, "", "")
	want = append(want, foundationBuildPayloads{ID: planFileOnly.ID, ProvisionerState: foundationState, PlanFile: foundationPlanFile})

	planDiffOnly := seed.build(t, f.rawDB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState})
	storePlanResult(f.ctx, t, f.cryptDBA, planDiffOnly.ID, nil, foundationPlanDiff)
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, planDiffOnly.ID, "", "", keyA, "")
	want = append(want, foundationBuildPayloads{ID: planDiffOnly.ID, ProvisionerState: foundationState, PlanDiff: foundationPlanDiff})

	outputsOnly := seed.build(t, f.rawDB, database.FoundationBuildTable{Action: database.FoundationBuildActionApply, ProvisionerState: foundationState})
	storeStateAndOutputs(f.ctx, t, f.cryptDBA, outputsOnly.ID, nil, foundationOutputs)
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, outputsOnly.ID, "", "", "", keyA)
	want = append(want, foundationBuildPayloads{ID: outputsOnly.ID, ProvisionerState: foundationState, Outputs: foundationOutputs})

	// A build stored with no cipher is left as it is.
	plain := seed.build(t, f.rawDB, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: foundationState,
		Outputs:          foundationOutputs,
	})
	want = append(want, foundationBuildPayloads{ID: plain.ID, ProvisionerState: foundationState, Outputs: foundationOutputs})

	f.decrypt(t)

	requireDBCryptKeyRevoked(f.ctx, t, f.rawDB, f.cipherA)
	for _, build := range want {
		require.Equal(t, build, readFoundationBuildPayloads(f.ctx, t, f.rawDB, build.ID))
	}
}

// TestDeleteFoundationBuilds covers the foundation_builds table. Delete
// clears the encrypted payloads in place and keeps the rows.
func TestDeleteFoundationBuilds(t *testing.T) {
	t.Parallel()
	f := newDeleteFixture(t)
	seed := seedFoundation(t, f.rawDB)
	keyA := f.cipherA.HexDigest()

	plan := seed.build(t, f.cryptDBA, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionPlan,
		ProvisionerState: foundationState,
		PlanFile:         foundationPlanFile,
		PlanDiff:         foundationPlanDiff,
	})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, plan.ID, keyA, keyA, keyA, "")
	apply := seed.build(t, f.cryptDBA, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: foundationState,
		Outputs:          foundationOutputs,
	})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, apply.ID, keyA, "", "", keyA)
	destroy := seed.build(t, f.cryptDBA, database.FoundationBuildTable{Action: database.FoundationBuildActionDestroy, ProvisionerState: foundationState})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, destroy.ID, keyA, "", "", "")

	// A payload that is not encrypted stays, on a build that also holds an
	// encrypted one and on a build that holds none.
	mixed := seed.build(t, f.rawDB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, ProvisionerState: foundationState})
	storePlanResult(f.ctx, t, f.cryptDBA, mixed.ID, foundationPlanFile, sql.NullString{})
	requireFoundationBuildKeyIDs(f.ctx, t, f.rawDB, mixed.ID, "", keyA, "", "")
	plain := seed.build(t, f.rawDB, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: foundationState,
		Outputs:          foundationOutputs,
	})
	plainPlan := seed.build(t, f.rawDB, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan, PlanDiff: foundationPlanDiff})

	f.delete(t)

	requireAllKeysRevoked(f.ctx, t, f.rawDB)
	require.Equal(t, foundationBuildPayloads{ID: plan.ID}, readFoundationBuildPayloads(f.ctx, t, f.rawDB, plan.ID))
	require.Equal(t, foundationBuildPayloads{ID: apply.ID}, readFoundationBuildPayloads(f.ctx, t, f.rawDB, apply.ID))
	require.Equal(t, foundationBuildPayloads{ID: destroy.ID}, readFoundationBuildPayloads(f.ctx, t, f.rawDB, destroy.ID))
	require.Equal(t, foundationBuildPayloads{ID: mixed.ID, ProvisionerState: foundationState}, readFoundationBuildPayloads(f.ctx, t, f.rawDB, mixed.ID))
	require.Equal(t, foundationBuildPayloads{ID: plain.ID, ProvisionerState: foundationState, Outputs: foundationOutputs}, readFoundationBuildPayloads(f.ctx, t, f.rawDB, plain.ID))
	require.Equal(t, foundationBuildPayloads{ID: plainPlan.ID, PlanDiff: foundationPlanDiff}, readFoundationBuildPayloads(f.ctx, t, f.rawDB, plainPlan.ID))
}
