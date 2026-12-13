package provisionerdserver_test

import (
	"context"
	crand "crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/oauth2"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
	"golang.org/x/xerrors"
	"google.golang.org/protobuf/types/known/timestamppb"
	"storj.io/drpc"
	"storj.io/drpc/drpcmux"
	"storj.io/drpc/drpcserver"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/buildinfo"
	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/oidctest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/notifications/notificationstest"
	agplprebuilds "github.com/coder/coder/v2/coderd/prebuilds"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/schedule"
	"github.com/coder/coder/v2/coderd/schedule/cron"
	"github.com/coder/coder/v2/coderd/telemetry"
	"github.com/coder/coder/v2/coderd/usage"
	"github.com/coder/coder/v2/coderd/wspubsub"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
	"github.com/coder/serpent"
)

// TestTokenIsRefreshedEarly creates a fake OIDC IDP that sets expiration times
// of the token to values that are "near expiration". Expiration being 10minutes
// earlier than it needs to be. The `ObtainOIDCAccessToken` should refresh these
// tokens early.
func TestTokenIsRefreshedEarly(t *testing.T) {
	t.Parallel()

	t.Run("WithCoderd", func(t *testing.T) {
		t.Parallel()
		tokenRefreshCount := 0
		fake := oidctest.NewFakeIDP(t,
			oidctest.WithServing(),
			oidctest.WithDefaultExpire(time.Minute*8),
			oidctest.WithRefresh(func(email string) error {
				tokenRefreshCount++
				return nil
			}),
		)
		cfg := fake.OIDCConfig(t, nil, func(cfg *coderd.OIDCConfig) {
			cfg.AllowSignups = true
		})
		db, ps := dbtestutil.NewDB(t)
		owner := coderdtest.New(t, &coderdtest.Options{
			OIDCConfig:               cfg,
			IncludeProvisionerDaemon: true,
			Database:                 db,
			Pubsub:                   ps,
		})
		first := coderdtest.CreateFirstUser(t, owner)
		version := coderdtest.CreateTemplateVersion(t, owner, first.OrganizationID, nil)
		coderdtest.AwaitTemplateVersionJobCompleted(t, owner, version.ID)
		template := coderdtest.CreateTemplate(t, owner, first.OrganizationID, version.ID)

		// Setup an OIDC user.
		//nolint:bodyclose // The login response is not read.
		client, _ := fake.Login(t, owner, map[string]any{
			"email":          "user@unauthorized.com",
			"email_verified": true,
			"sub":            uuid.NewString(),
		})

		// Creating a workspace should refresh the oidc early.
		tokenRefreshCount = 0
		wrk := coderdtest.CreateWorkspace(t, client, template.ID)
		coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, wrk.LatestBuild.ID)
		require.Equal(t, 1, tokenRefreshCount)
	})
}

//nolint:tparallel,paralleltest // Sub tests need to run sequentially.
func TestTokenIsRefreshedEarlyWithoutCoderd(t *testing.T) {
	t.Parallel()
	tokenRefreshCount := 0
	fake := oidctest.NewFakeIDP(t,
		oidctest.WithServing(),
		oidctest.WithDefaultExpire(time.Minute*8),
		oidctest.WithRefresh(func(email string) error {
			tokenRefreshCount++
			return nil
		}),
	)
	cfg := fake.OIDCConfig(t, nil)

	// Fetch a valid token from the fake OIDC provider
	token, err := fake.GenerateAuthenticatedToken(map[string]any{
		"email":          "user@unauthorized.com",
		"email_verified": true,
		"sub":            uuid.NewString(),
	})
	require.NoError(t, err)

	db, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	dbgen.UserLink(t, db, database.UserLink{
		UserID:            user.ID,
		LoginType:         database.LoginTypeOIDC,
		LinkedID:          "foo",
		OAuthAccessToken:  token.AccessToken,
		OAuthRefreshToken: token.RefreshToken,
		// The oauth expiry does not really matter, since each test will manually control
		// this value.
		OAuthExpiry: dbtime.Now().Add(time.Hour),
	})

	setLinkExpiration := func(t *testing.T, exp time.Time) database.UserLink {
		ctx := testutil.Context(t, testutil.WaitShort)
		links, err := db.GetUserLinksByUserID(ctx, user.ID)
		require.NoError(t, err)
		require.Len(t, links, 1)
		link := links[0]

		newLink, err := db.UpdateUserLink(ctx, database.UpdateUserLinkParams{
			OAuthAccessToken:       link.OAuthAccessToken,
			OAuthAccessTokenKeyID:  link.OAuthAccessTokenKeyID,
			OAuthRefreshToken:      link.OAuthRefreshToken,
			OAuthRefreshTokenKeyID: link.OAuthRefreshTokenKeyID,
			OAuthExpiry:            exp,
			Claims:                 link.Claims,
			UserID:                 link.UserID,
			LoginType:              link.LoginType,
		})
		require.NoError(t, err)
		return newLink
	}

	for _, c := range []struct {
		name string
		// expires is a function to return a more up to date "now".
		// Because the oauth library is calling `time.Now()`, we cannot use
		// mocked clocks.
		expires         func() time.Time
		refreshExpected bool
	}{
		{
			name:            "ZeroExpiry",
			expires:         func() time.Time { return time.Time{} },
			refreshExpected: false,
		},
		{
			name:            "LongExpired",
			expires:         func() time.Time { return dbtime.Now().Add(-time.Hour) },
			refreshExpected: true,
		},
		{
			name:            "EdgeExpired",
			expires:         func() time.Time { return dbtime.Now().Add(-time.Minute * 10) },
			refreshExpected: true,
		},
		{
			name:            "RecentExpired",
			expires:         func() time.Time { return dbtime.Now().Add(-time.Second * -1) },
			refreshExpected: true,
		},

		{
			name:            "Future",
			expires:         func() time.Time { return dbtime.Now().Add(time.Hour) },
			refreshExpected: false,
		},
		{
			name:            "FutureWithinRefreshWindow",
			expires:         func() time.Time { return dbtime.Now().Add(time.Minute * 8) },
			refreshExpected: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := testutil.Context(t, testutil.WaitShort)
			oldLink := setLinkExpiration(t, c.expires())
			tokenRefreshCount = 0
			_, err := provisionerdserver.ObtainOIDCAccessToken(ctx, testutil.Logger(t), db, cfg, user.ID)
			require.NoError(t, err)
			links, err := db.GetUserLinksByUserID(ctx, user.ID)
			require.NoError(t, err)
			require.Len(t, links, 1)
			newLink := links[0]

			if c.refreshExpected {
				require.Equal(t, 1, tokenRefreshCount)

				require.NotEqual(t, oldLink.OAuthAccessToken, newLink.OAuthAccessToken)
				require.NotEqual(t, oldLink.OAuthRefreshToken, newLink.OAuthRefreshToken)
			} else {
				require.Equal(t, 0, tokenRefreshCount)
				require.Equal(t, oldLink.OAuthAccessToken, newLink.OAuthAccessToken)
				require.Equal(t, oldLink.OAuthRefreshToken, newLink.OAuthRefreshToken)
			}
		})
	}
}

func testTemplateScheduleStore() *atomic.Pointer[schedule.TemplateScheduleStore] {
	poitr := &atomic.Pointer[schedule.TemplateScheduleStore]{}
	store := schedule.NewAGPLTemplateScheduleStore()
	poitr.Store(&store)
	return poitr
}

func testUserQuietHoursScheduleStore() *atomic.Pointer[schedule.UserQuietHoursScheduleStore] {
	poitr := &atomic.Pointer[schedule.UserQuietHoursScheduleStore]{}
	store := schedule.NewAGPLUserQuietHoursScheduleStore()
	poitr.Store(&store)
	return poitr
}

func testUsageInserter() *atomic.Pointer[usage.Inserter] {
	poitr := &atomic.Pointer[usage.Inserter]{}
	inserter := usage.NewAGPLInserter()
	poitr.Store(&inserter)
	return poitr
}

func TestAcquireJob_LongPoll(t *testing.T) {
	t.Parallel()
	//nolint:dogsled
	srv, _, _, _ := setup(t, false, &overrides{acquireJobLongPollDuration: time.Microsecond})
	job, err := srv.AcquireJob(context.Background(), nil)
	require.NoError(t, err)
	require.Equal(t, &proto.AcquiredJob{}, job)
}

func TestAcquireJobWithCancel_Cancel(t *testing.T) {
	t.Parallel()
	//nolint:dogsled
	srv, _, _, _ := setup(t, false, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
	defer cancel()
	fs := newFakeStream(ctx)
	errCh := make(chan error)
	go func() {
		errCh <- srv.AcquireJobWithCancel(fs)
	}()
	fs.cancel()
	select {
	case <-ctx.Done():
		t.Fatal("timed out waiting for AcquireJobWithCancel")
	case err := <-errCh:
		require.NoError(t, err)
	}
	job, err := fs.waitForJob()
	require.NoError(t, err)
	require.NotNil(t, job)
	require.Equal(t, "", job.JobId)
}

// TestAcquireJob_ProvisionerKeyDeleted verifies that acquiring a job fails and
// the session is canceled once the provisioner key the daemon authenticated
// with is deleted.
func TestAcquireJob_ProvisionerKeyDeleted(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		acquire func(context.Context, proto.DRPCProvisionerDaemonServer) error
	}{
		{name: "Deprecated", acquire: func(ctx context.Context, srv proto.DRPCProvisionerDaemonServer) error {
			_, err := srv.AcquireJob(ctx, nil)
			return err
		}},
		{name: "WithCancel", acquire: func(ctx context.Context, srv proto.DRPCProvisionerDaemonServer) error {
			fs := newFakeStream(ctx)
			errCh := make(chan error, 1)
			go func() { errCh <- srv.AcquireJobWithCancel(fs) }()
			// Cancel so the present-key acquire returns an empty job promptly; on
			// the deleted-key path the key check returns before this is read.
			fs.cancel()
			return <-errCh
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			// setup ties the daemon to a deletable key with this ID; sessionCancel
			// records the teardown. A short poll keeps the present-key acquire from
			// blocking.
			keyID := uuid.New()
			sessionCanceled := make(chan struct{})
			srv, srvDB, _, _ := setup(t, false, &overrides{
				keyID:                      keyID,
				acquireJobLongPollDuration: testutil.IntervalFast,
				sessionCancel:              sync.OnceFunc(func() { close(sessionCanceled) }),
			})

			// While the key exists, acquiring returns without error.
			require.NoError(t, tc.acquire(ctx, srv))

			// Once the key is deleted, acquiring must fail and the session must be
			// canceled rather than left polling a deleted key.
			err := srvDB.DeleteProvisionerKey(dbauthz.AsProvisionerd(ctx), keyID)
			require.NoError(t, err)

			err = tc.acquire(ctx, srv)
			require.ErrorIs(t, err, provisionerdserver.ErrProvisionerKeyDeleted)
			testutil.TryReceive(ctx, t, sessionCanceled)
		})
	}
}

// TestAcquireJob_ReservedProvisionerKey verifies that daemons using a reserved
// provisioner key, which cannot be deleted, are not blocked by the key check.
func TestAcquireJob_ReservedProvisionerKey(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	//nolint:dogsled
	srv, _, _, _ := setup(t, false, &overrides{
		keyID:                      codersdk.ProvisionerKeyUUIDPSK,
		acquireJobLongPollDuration: testutil.IntervalFast,
	})
	job, err := srv.AcquireJob(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, &proto.AcquiredJob{}, job)
}

func TestHeartbeat(t *testing.T) {
	t.Parallel()

	numBeats := 3
	ctx := testutil.Context(t, testutil.WaitShort)
	heartbeatChan := make(chan struct{})
	heartbeatFn := func(hbCtx context.Context) error {
		t.Log("heartbeat")
		select {
		case <-hbCtx.Done():
			return hbCtx.Err()
		case heartbeatChan <- struct{}{}:
			return nil
		}
	}
	//nolint:dogsled
	_, _, _, _ = setup(t, false, &overrides{
		ctx:               ctx,
		heartbeatFn:       heartbeatFn,
		heartbeatInterval: testutil.IntervalFast,
	})

	for i := 0; i < numBeats; i++ {
		testutil.TryReceive(ctx, t, heartbeatChan)
	}
	// goleak.VerifyTestMain ensures that the heartbeat goroutine does not leak
}

// TestHeartbeat_ProvisionerKeyDeleted verifies that the heartbeat loop cancels
// the session once the daemon's deletable key no longer exists.
func TestHeartbeat_ProvisionerKeyDeleted(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	keyID := uuid.New()
	sessionCanceled := make(chan struct{})
	//nolint:dogsled
	_, db, _, _ := setup(t, false, &overrides{
		keyID:             keyID,
		heartbeatInterval: testutil.IntervalFast,
		sessionCancel:     sync.OnceFunc(func() { close(sessionCanceled) }),
	})

	// While the key exists, heartbeats must not cancel the session.
	select {
	case <-sessionCanceled:
		t.Fatal("session canceled while key exists")
	default:
	}

	err := db.DeleteProvisionerKey(dbauthz.AsProvisionerd(ctx), keyID)
	require.NoError(t, err)

	// A subsequent heartbeat tick must observe the deletion and cancel the
	// session.
	testutil.TryReceive(ctx, t, sessionCanceled)
}

func TestAcquireJob(t *testing.T) {
	t.Parallel()

	// These test acquiring a single job without canceling, and tests both AcquireJob (deprecated) and
	// AcquireJobWithCancel as the way to get the job.
	cases := []struct {
		name    string
		acquire func(context.Context, proto.DRPCProvisionerDaemonServer) (*proto.AcquiredJob, error)
	}{
		{name: "Deprecated", acquire: func(ctx context.Context, srv proto.DRPCProvisionerDaemonServer) (*proto.AcquiredJob, error) {
			return srv.AcquireJob(ctx, nil)
		}},
		{name: "WithCancel", acquire: func(ctx context.Context, srv proto.DRPCProvisionerDaemonServer) (*proto.AcquiredJob, error) {
			fs := newFakeStream(ctx)
			err := srv.AcquireJobWithCancel(fs)
			if err != nil {
				return nil, err
			}
			return fs.waitForJob()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name+"_JobTypeNotAccepted", func(t *testing.T) {
			t.Parallel()
			srv, db, ps, pd := setup(t, false, nil)
			ctx := testutil.Context(t, testutil.WaitShort)

			// A foundation build queued ahead of a template version import.
			user := dbgen.User(t, db, database.User{})
			file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
			now := dbtime.Now()
			foundationBuild := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				CreatedAt:     now.Add(-time.Minute),
				FileID:        file.ID,
				InitiatorID:   user.ID,
				Provisioner:   database.ProvisionerTypeEcho,
				StorageMethod: database.ProvisionerStorageMethodFile,
				Type:          database.ProvisionerJobTypeFoundationBuild,
				Tags:          pd.Tags,
			})
			templateImport := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				CreatedAt:     now,
				FileID:        file.ID,
				InitiatorID:   user.ID,
				Provisioner:   database.ProvisionerTypeEcho,
				StorageMethod: database.ProvisionerStorageMethodFile,
				Type:          database.ProvisionerJobTypeTemplateVersionImport,
				Tags:          pd.Tags,
			})

			job, err := tc.acquire(ctx, srv)
			require.NoError(t, err)
			require.Equal(t, templateImport.ID.String(), job.JobId)
			foundationBuild, err = db.GetProvisionerJobByID(ctx, foundationBuild.ID)
			require.NoError(t, err)
			require.False(t, foundationBuild.WorkerID.Valid)
		})
		// The job's input names no build.
		t.Run(tc.name+"_FoundationBuildNotFound", func(t *testing.T) {
			t.Parallel()
			logSink := &recordingSlogSink{}
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
			srv, db, ps, pd := setup(t, false, &overrides{
				jobTypes:           append(database.DefaultProvisionerDaemonJobTypes(), database.ProvisionerJobTypeFoundationBuild),
				provisionerdLogger: &logger,
			})
			ctx := testutil.Context(t, testutil.WaitShort)

			user := dbgen.User(t, db, database.User{})
			file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
			foundationBuild := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				FileID:        file.ID,
				InitiatorID:   user.ID,
				Provisioner:   database.ProvisionerTypeEcho,
				StorageMethod: database.ProvisionerStorageMethodFile,
				Type:          database.ProvisionerJobTypeFoundationBuild,
				Tags:          pd.Tags,
			})

			_, err := tc.acquire(ctx, srv)
			require.ErrorContains(t, err, foundationHandOverFailed)
			foundationBuild, err = db.GetProvisionerJobByID(ctx, foundationBuild.ID)
			require.NoError(t, err)
			require.Equal(t, pd.ID, foundationBuild.WorkerID.UUID)
			require.True(t, foundationBuild.CompletedAt.Valid)
			require.Equal(t, foundationHandOverFailed, foundationBuild.Error.String)
			// The cause is in the server's log, with the job's ID.
			var causes []slog.SinkEntry
			for _, entry := range logSink.Entries() {
				if entry.Message == "hand over foundation build" {
					causes = append(causes, entry)
				}
			}
			require.Len(t, causes, 1)
			require.Equal(t, slog.LevelError, causes[0].Level)
			fields := slogFieldsByName(causes[0].Fields)
			require.Equal(t, foundationBuild.ID, fields["job_id"])
			require.ErrorContains(t, fields["error"].(error), "get foundation build")
		})
		t.Run(tc.name+"_InitiatorNotFound", func(t *testing.T) {
			t.Parallel()
			srv, db, _, pd := setup(t, false, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
			defer cancel()

			dryRun, err := db.InsertProvisionerJob(context.Background(), database.InsertProvisionerJobParams{
				OrganizationID: pd.OrganizationID,
				ID:             uuid.New(),
				InitiatorID:    uuid.New(),
				Provisioner:    database.ProvisionerTypeEcho,
				StorageMethod:  database.ProvisionerStorageMethodFile,
				Type:           database.ProvisionerJobTypeTemplateVersionDryRun,
				Input:          json.RawMessage("{}"),
				Tags:           pd.Tags,
			})
			require.NoError(t, err)
			_, err = tc.acquire(ctx, srv)
			require.ErrorContains(t, err, "sql: no rows in result set")
			// Only the job of a foundation build gets a line in its log when
			// it is not handed out.
			logs, err := db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{
				JobID:        dryRun.ID,
				CreatedAfter: -1,
			})
			require.NoError(t, err)
			require.Empty(t, logs)
		})
		for _, prebuiltWorkspaceBuildStage := range []sdkproto.PrebuiltWorkspaceBuildStage{
			sdkproto.PrebuiltWorkspaceBuildStage_NONE,
			sdkproto.PrebuiltWorkspaceBuildStage_CREATE,
			sdkproto.PrebuiltWorkspaceBuildStage_CLAIM,
		} {
			t.Run(tc.name+"_WorkspaceBuildJob_Stage"+prebuiltWorkspaceBuildStage.String(), func(t *testing.T) {
				t.Parallel()
				// Set the max session token lifetime so we can assert we
				// create an API key with an expiration within the bounds of the
				// deployment config.
				dv := &codersdk.DeploymentValues{
					Sessions: codersdk.SessionLifetime{
						MaximumTokenDuration: serpent.Duration(time.Hour),
					},
				}
				gitAuthProvider := &sdkproto.ExternalAuthProviderResource{
					Id: "github",
				}

				srv, db, ps, pd := setup(t, false, &overrides{
					deploymentValues: dv,
					externalAuthConfigs: []*externalauth.Config{{
						ID:                       gitAuthProvider.Id,
						InstrumentedOAuth2Config: &testutil.OAuth2Config{},
						RefreshGroup:             new(singleflight.Group),
					}},
				})
				ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
				defer cancel()

				user := dbgen.User(t, db, database.User{})
				group1 := dbgen.Group(t, db, database.Group{
					Name:           "group1",
					OrganizationID: pd.OrganizationID,
				})
				sshKey := dbgen.GitSSHKey(t, db, database.GitSSHKey{
					UserID: user.ID,
				})
				err := db.InsertGroupMember(ctx, database.InsertGroupMemberParams{
					UserID:  user.ID,
					GroupID: group1.ID,
				})
				require.NoError(t, err)
				dbgen.OrganizationMember(t, db, database.OrganizationMember{
					UserID:         user.ID,
					OrganizationID: pd.OrganizationID,
					Roles:          []string{rbac.RoleOrgAuditor()},
				})

				// Add extra erroneous roles
				secondOrg := dbgen.Organization(t, db, database.Organization{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{
					UserID:         user.ID,
					OrganizationID: secondOrg.ID,
					Roles:          []string{rbac.RoleOrgAuditor()},
				})

				link := dbgen.UserLink(t, db, database.UserLink{
					LoginType:        database.LoginTypeOIDC,
					UserID:           user.ID,
					OAuthExpiry:      dbtime.Now().Add(time.Hour),
					OAuthAccessToken: "access-token",
				})
				ealink := dbgen.ExternalAuthLink(t, db, database.ExternalAuthLink{
					ProviderID: gitAuthProvider.Id,
					UserID:     user.ID,
				})
				template := dbgen.Template(t, db, database.Template{
					Name:           "template",
					Provisioner:    database.ProvisionerTypeEcho,
					OrganizationID: pd.OrganizationID,
					CreatedBy:      user.ID,
				})
				file := dbgen.File(t, db, database.File{CreatedBy: user.ID, Hash: "1"})
				versionFile := dbgen.File(t, db, database.File{CreatedBy: user.ID, Hash: "2"})
				version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
					CreatedBy:      user.ID,
					OrganizationID: pd.OrganizationID,
					TemplateID: uuid.NullUUID{
						UUID:  template.ID,
						Valid: true,
					},
					JobID: uuid.New(),
				})
				externalAuthProviders, err := json.Marshal([]database.ExternalAuthProvider{{
					ID:       gitAuthProvider.Id,
					Optional: gitAuthProvider.Optional,
				}})
				require.NoError(t, err)
				err = db.UpdateTemplateVersionExternalAuthProvidersByJobID(ctx, database.UpdateTemplateVersionExternalAuthProvidersByJobIDParams{
					JobID:                 version.JobID,
					ExternalAuthProviders: json.RawMessage(externalAuthProviders),
					UpdatedAt:             dbtime.Now(),
				})
				require.NoError(t, err)
				// Import version job
				_ = dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
					OrganizationID: pd.OrganizationID,
					ID:             version.JobID,
					InitiatorID:    user.ID,
					FileID:         versionFile.ID,
					Provisioner:    database.ProvisionerTypeEcho,
					StorageMethod:  database.ProvisionerStorageMethodFile,
					Type:           database.ProvisionerJobTypeTemplateVersionImport,
					Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
						TemplateVersionID: version.ID,
						UserVariableValues: []codersdk.VariableValue{
							{Name: "second", Value: "bah"},
						},
					})),
				})
				_ = dbgen.TemplateVersionVariable(t, db, database.TemplateVersionVariable{
					TemplateVersionID: version.ID,
					Name:              "first",
					Value:             "first_value",
					DefaultValue:      "default_value",
					Sensitive:         true,
				})
				_ = dbgen.TemplateVersionVariable(t, db, database.TemplateVersionVariable{
					TemplateVersionID: version.ID,
					Name:              "second",
					Value:             "second_value",
					DefaultValue:      "default_value",
					Required:          true,
					Sensitive:         false,
				})
				workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
					TemplateID:     template.ID,
					OwnerID:        user.ID,
					OrganizationID: pd.OrganizationID,
				})
				buildID := uuid.New()
				dbJob := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
					OrganizationID: pd.OrganizationID,
					InitiatorID:    user.ID,
					Provisioner:    database.ProvisionerTypeEcho,
					StorageMethod:  database.ProvisionerStorageMethodFile,
					FileID:         file.ID,
					Type:           database.ProvisionerJobTypeWorkspaceBuild,
					Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
						WorkspaceBuildID: buildID,
					})),
					Tags: pd.Tags,
				})
				build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
					ID:                buildID,
					WorkspaceID:       workspace.ID,
					BuildNumber:       1,
					JobID:             dbJob.ID,
					TemplateVersionID: version.ID,
					Transition:        database.WorkspaceTransitionStart,
					Reason:            database.BuildReasonInitiator,
				})

				var agent database.WorkspaceAgent
				if prebuiltWorkspaceBuildStage == sdkproto.PrebuiltWorkspaceBuildStage_CLAIM {
					resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
						JobID: dbJob.ID,
					})
					agent = dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
						ResourceID: resource.ID,
						AuthToken:  uuid.New(),
					})
					buildID := uuid.New()
					input := provisionerdserver.WorkspaceProvisionJob{
						WorkspaceBuildID:            buildID,
						PrebuiltWorkspaceBuildStage: prebuiltWorkspaceBuildStage,
					}
					dbJob = database.ProvisionerJob{
						OrganizationID: pd.OrganizationID,
						InitiatorID:    user.ID,
						Provisioner:    database.ProvisionerTypeEcho,
						StorageMethod:  database.ProvisionerStorageMethodFile,
						FileID:         file.ID,
						Type:           database.ProvisionerJobTypeWorkspaceBuild,
						Input:          must(json.Marshal(input)),
						Tags:           pd.Tags,
					}
					dbJob = dbgen.ProvisionerJob(t, db, ps, dbJob)
					// At this point we have an unclaimed workspace and build, now we need to setup the claim
					// build.
					build = database.WorkspaceBuild{
						ID:                buildID,
						WorkspaceID:       workspace.ID,
						BuildNumber:       2,
						JobID:             dbJob.ID,
						TemplateVersionID: version.ID,
						Transition:        database.WorkspaceTransitionStart,
						Reason:            database.BuildReasonInitiator,
						InitiatorID:       user.ID,
					}
					build = dbgen.WorkspaceBuild(t, db, build)
				}

				startPublished := make(chan struct{})
				var closed bool
				closeStartSubscribe, err := ps.SubscribeWithErr(wspubsub.WorkspaceEventChannel(workspace.OwnerID),
					wspubsub.HandleWorkspaceEvent(
						func(_ context.Context, e wspubsub.WorkspaceEvent, err error) {
							if err != nil {
								return
							}
							if e.Kind == wspubsub.WorkspaceEventKindStateChange && e.WorkspaceID == workspace.ID {
								if !closed {
									close(startPublished)
									closed = true
								}
							}
						}))
				require.NoError(t, err)
				defer closeStartSubscribe()

				var job *proto.AcquiredJob

				for {
					// Grab jobs until we find the workspace build job. There is also
					// an import version job that we need to ignore.
					job, err = tc.acquire(ctx, srv)
					require.NoError(t, err)
					if job, ok := job.Type.(*proto.AcquiredJob_WorkspaceBuild_); ok {
						// In the case of a prebuild claim, there is a second build, which is the
						// one that we're interested in.
						if prebuiltWorkspaceBuildStage == sdkproto.PrebuiltWorkspaceBuildStage_CLAIM &&
							job.WorkspaceBuild.Metadata.PrebuiltWorkspaceBuildStage != prebuiltWorkspaceBuildStage {
							continue
						}
						break
					}
				}

				<-startPublished

				if wk, ok := job.Type.(*proto.AcquiredJob_WorkspaceBuild_); ok {
					slices.SortFunc(wk.WorkspaceBuild.Metadata.WorkspaceOwnerRbacRoles, func(a, b *sdkproto.Role) int {
						return strings.Compare(a.Name+a.OrgId, b.Name+b.OrgId)
					})
				}
				got, err := json.Marshal(job.Type)
				require.NoError(t, err)

				// Validate that a session token is generated during the job.
				sessionToken := job.Type.(*proto.AcquiredJob_WorkspaceBuild_).WorkspaceBuild.Metadata.WorkspaceOwnerSessionToken
				require.NotEmpty(t, sessionToken)
				toks := strings.Split(sessionToken, "-")
				require.Len(t, toks, 2, "invalid api key")
				key, err := db.GetAPIKeyByID(ctx, toks[0])
				require.NoError(t, err)
				require.Equal(t, int64(dv.Sessions.MaximumTokenDuration.Value().Seconds()), key.LifetimeSeconds)
				require.WithinDuration(t, dbtime.Now().Add(dv.Sessions.MaximumTokenDuration.Value()), key.ExpiresAt, time.Minute)

				wantedMetadata := &sdkproto.Metadata{
					CoderUrl:                      (&url.URL{}).String(),
					WorkspaceTransition:           sdkproto.WorkspaceTransition_START,
					WorkspaceName:                 workspace.Name,
					WorkspaceOwner:                user.Username,
					WorkspaceOwnerEmail:           user.Email,
					WorkspaceOwnerName:            user.Name,
					WorkspaceOwnerOidcAccessToken: link.OAuthAccessToken,
					WorkspaceOwnerGroups:          []string{"Everyone", group1.Name},
					WorkspaceId:                   workspace.ID.String(),
					WorkspaceOwnerId:              user.ID.String(),
					TemplateId:                    template.ID.String(),
					TemplateName:                  template.Name,
					TemplateVersion:               version.Name,
					TemplateVersionId:             version.ID.String(),
					WorkspaceOwnerSessionToken:    sessionToken,
					WorkspaceOwnerSshPublicKey:    sshKey.PublicKey,
					WorkspaceOwnerSshPrivateKey:   sshKey.PrivateKey,
					WorkspaceBuildId:              build.ID.String(),
					WorkspaceOwnerLoginType:       string(user.LoginType),
					WorkspaceOwnerRbacRoles:       []*sdkproto.Role{{Name: rbac.RoleOrgMember(), OrgId: pd.OrganizationID.String()}, {Name: "member", OrgId: ""}, {Name: rbac.RoleOrgAuditor(), OrgId: pd.OrganizationID.String()}, {Name: rbac.RoleOrgWorkspaceAccess(), OrgId: pd.OrganizationID.String()}, {Name: rbac.RoleAgentsAccess(), OrgId: pd.OrganizationID.String()}},
				}
				if prebuiltWorkspaceBuildStage == sdkproto.PrebuiltWorkspaceBuildStage_CLAIM {
					// For claimed prebuilds, we expect the prebuild state to be set to CLAIM
					// and we expect tokens from the first build to be set for reuse
					wantedMetadata.PrebuiltWorkspaceBuildStage = prebuiltWorkspaceBuildStage
					wantedMetadata.RunningAgentAuthTokens = append(wantedMetadata.RunningAgentAuthTokens, &sdkproto.RunningAgentAuthToken{
						AgentId: agent.ID.String(),
						Token:   agent.AuthToken.String(),
					})
				}

				slices.SortFunc(wantedMetadata.WorkspaceOwnerRbacRoles, func(a, b *sdkproto.Role) int {
					return strings.Compare(a.Name+a.OrgId, b.Name+b.OrgId)
				})
				want, err := json.Marshal(&proto.AcquiredJob_WorkspaceBuild_{
					WorkspaceBuild: &proto.AcquiredJob_WorkspaceBuild{
						WorkspaceBuildId: build.ID.String(),
						WorkspaceName:    workspace.Name,
						VariableValues: []*sdkproto.VariableValue{
							{
								Name:      "first",
								Value:     "first_value",
								Sensitive: true,
							},
							{
								Name:  "second",
								Value: "second_value",
							},
						},
						ExternalAuthProviders: []*sdkproto.ExternalAuthProvider{{
							Id:          gitAuthProvider.Id,
							AccessToken: ealink.OAuthAccessToken,
						}},
						Metadata: wantedMetadata,
					},
				})
				require.NoError(t, err)

				require.JSONEq(t, string(want), string(got))

				stopbuildID := uuid.New()
				stopJob := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
					ID:            stopbuildID,
					InitiatorID:   user.ID,
					Provisioner:   database.ProvisionerTypeEcho,
					StorageMethod: database.ProvisionerStorageMethodFile,
					FileID:        file.ID,
					Type:          database.ProvisionerJobTypeWorkspaceBuild,
					Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
						WorkspaceBuildID: stopbuildID,
					})),
					Tags: pd.Tags,
				})
				// Assert that we delete the session token whenever
				// a stop is issued.
				_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
					ID:                stopbuildID,
					WorkspaceID:       workspace.ID,
					BuildNumber:       3,
					JobID:             stopJob.ID,
					TemplateVersionID: version.ID,
					Transition:        database.WorkspaceTransitionStop,
					Reason:            database.BuildReasonInitiator,
				})

				stopPublished := make(chan struct{})
				closeStopSubscribe, err := ps.SubscribeWithErr(wspubsub.WorkspaceEventChannel(workspace.OwnerID),
					wspubsub.HandleWorkspaceEvent(
						func(_ context.Context, e wspubsub.WorkspaceEvent, err error) {
							if err != nil {
								return
							}
							if e.Kind == wspubsub.WorkspaceEventKindStateChange && e.WorkspaceID == workspace.ID {
								close(stopPublished)
							}
						}))
				require.NoError(t, err)
				defer closeStopSubscribe()

				// Grab jobs until we find the workspace build job. There is also
				// an import version job that we need to ignore.
				job, err = tc.acquire(ctx, srv)
				require.NoError(t, err)
				_, ok := job.Type.(*proto.AcquiredJob_WorkspaceBuild_)
				require.True(t, ok, "acquired job not a workspace build?")

				<-stopPublished

				// Validate that a session token is deleted during a stop job.
				sessionToken = job.Type.(*proto.AcquiredJob_WorkspaceBuild_).WorkspaceBuild.Metadata.WorkspaceOwnerSessionToken
				require.Empty(t, sessionToken)
				_, err = db.GetAPIKeyByID(ctx, key.ID)
				require.ErrorIs(t, err, sql.ErrNoRows)
			})
		}
		t.Run(tc.name+"_TemplateVersionDryRun", func(t *testing.T) {
			t.Parallel()
			srv, db, ps, pd := setup(t, false, nil)
			ctx := context.Background()

			user := dbgen.User(t, db, database.User{})
			version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
				CreatedBy:      user.ID,
				OrganizationID: pd.OrganizationID,
			})
			file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
			_ = dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				InitiatorID:   user.ID,
				Provisioner:   database.ProvisionerTypeEcho,
				StorageMethod: database.ProvisionerStorageMethodFile,
				FileID:        file.ID,
				Type:          database.ProvisionerJobTypeTemplateVersionDryRun,
				Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
					TemplateVersionID: version.ID,
					WorkspaceName:     "testing",
				})),
				Tags: pd.Tags,
			})

			job, err := tc.acquire(ctx, srv)
			require.NoError(t, err)

			// sort
			if wk, ok := job.Type.(*proto.AcquiredJob_WorkspaceBuild_); ok {
				slices.SortFunc(wk.WorkspaceBuild.Metadata.WorkspaceOwnerRbacRoles, func(a, b *sdkproto.Role) int {
					return strings.Compare(a.Name+a.OrgId, b.Name+b.OrgId)
				})
			}

			got, err := json.Marshal(job.Type)
			require.NoError(t, err)

			want, err := json.Marshal(&proto.AcquiredJob_TemplateDryRun_{
				TemplateDryRun: &proto.AcquiredJob_TemplateDryRun{
					Metadata: &sdkproto.Metadata{
						CoderUrl:             (&url.URL{}).String(),
						WorkspaceName:        "testing",
						WorkspaceOwnerGroups: []string{database.EveryoneGroup},
					},
				},
			})
			require.NoError(t, err)
			require.JSONEq(t, string(want), string(got))
		})
		t.Run(tc.name+"_TemplateVersionImport", func(t *testing.T) {
			t.Parallel()
			srv, db, ps, pd := setup(t, false, nil)
			ctx := context.Background()

			user := dbgen.User(t, db, database.User{})
			file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
			_ = dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				FileID:        file.ID,
				InitiatorID:   user.ID,
				Provisioner:   database.ProvisionerTypeEcho,
				StorageMethod: database.ProvisionerStorageMethodFile,
				Type:          database.ProvisionerJobTypeTemplateVersionImport,
				Tags:          pd.Tags,
			})

			job, err := tc.acquire(ctx, srv)
			require.NoError(t, err)

			got, err := json.Marshal(job.Type)
			require.NoError(t, err)

			want, err := json.Marshal(&proto.AcquiredJob_TemplateImport_{
				TemplateImport: &proto.AcquiredJob_TemplateImport{
					Metadata: &sdkproto.Metadata{
						CoderUrl:             (&url.URL{}).String(),
						WorkspaceOwnerGroups: []string{database.EveryoneGroup},
						TemplateVersionId:    uuid.Nil.String(),
					},
				},
			})
			require.NoError(t, err)
			require.JSONEq(t, string(want), string(got))
		})
		t.Run(tc.name+"_TemplateVersionImportWithUserVariable", func(t *testing.T) {
			t.Parallel()
			srv, db, ps, pd := setup(t, false, nil)

			user := dbgen.User(t, db, database.User{})
			version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
				CreatedBy:      user.ID,
				OrganizationID: pd.OrganizationID,
			})
			file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
			_ = dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				FileID:        file.ID,
				InitiatorID:   user.ID,
				Provisioner:   database.ProvisionerTypeEcho,
				StorageMethod: database.ProvisionerStorageMethodFile,
				Type:          database.ProvisionerJobTypeTemplateVersionImport,
				Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
					TemplateVersionID: version.ID,
					UserVariableValues: []codersdk.VariableValue{
						{Name: "first", Value: "first_value"},
					},
				})),
				Tags: pd.Tags,
			})

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
			defer cancel()

			job, err := tc.acquire(ctx, srv)
			require.NoError(t, err)

			got, err := json.Marshal(job.Type)
			require.NoError(t, err)

			want, err := json.Marshal(&proto.AcquiredJob_TemplateImport_{
				TemplateImport: &proto.AcquiredJob_TemplateImport{
					UserVariableValues: []*sdkproto.VariableValue{
						{Name: "first", Sensitive: true, Value: "first_value"},
					},
					Metadata: &sdkproto.Metadata{
						CoderUrl:             (&url.URL{}).String(),
						WorkspaceOwnerGroups: []string{database.EveryoneGroup},
						TemplateVersionId:    version.ID.String(),
					},
				},
			})
			require.NoError(t, err)
			require.JSONEq(t, string(want), string(got))
		})
		t.Run(tc.name+"_TemplateVersionImportTooLarge", func(t *testing.T) {
			t.Parallel()
			srv, db, ps, pd := setup(t, false, nil)
			ctx := testutil.Context(t, testutil.WaitShort)

			// The job is larger than drpcsdk.MaxMessageSize by its files
			// alone, and smaller than the connection carries.
			user := dbgen.User(t, db, database.User{})
			file := dbgen.File(t, db, database.File{
				CreatedBy: user.ID,
				Data:      make([]byte, drpcsdk.MaxMessageSize),
			})
			templateImport := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				FileID:        file.ID,
				InitiatorID:   user.ID,
				Provisioner:   database.ProvisionerTypeEcho,
				StorageMethod: database.ProvisionerStorageMethodFile,
				Type:          database.ProvisionerJobTypeTemplateVersionImport,
				Tags:          pd.Tags,
			})

			_, err := tc.acquire(ctx, srv)
			require.ErrorContains(t, err, "payload was too big")
			templateImport, err = db.GetProvisionerJobByID(ctx, templateImport.ID)
			require.NoError(t, err)
			require.True(t, templateImport.CompletedAt.Valid)
			require.Regexp(t, fmt.Sprintf(`^payload was too big: \d+ > %d$`, drpcsdk.MaxMessageSize), templateImport.Error.String)
		})
	}
}

func TestAcquireJob_ModuleCache(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                    string
		deploymentDisablesCache bool
		expectModulesFile       bool
	}{
		{name: "Enabled", expectModulesFile: true},
		// The deployment setting wins even though the template does not opt out.
		{name: "DeploymentDisabled", deploymentDisablesCache: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dv := coderdtest.DeploymentValues(t)
			dv.Provisioner.DisableModuleCache = serpent.Bool(tc.deploymentDisablesCache)
			srv, db, ps, pd := setup(t, false, &overrides{deploymentValues: dv})
			ctx := testutil.Context(t, testutil.WaitShort)

			user := dbgen.User(t, db, database.User{})
			template := dbgen.Template(t, db, database.Template{
				Provisioner:    database.ProvisionerTypeEcho,
				OrganizationID: pd.OrganizationID,
				CreatedBy:      user.ID,
			})
			version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
				CreatedBy:      user.ID,
				OrganizationID: pd.OrganizationID,
				TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
				JobID:          uuid.New(),
			})
			_ = dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				OrganizationID: pd.OrganizationID,
				ID:             version.JobID,
				InitiatorID:    user.ID,
				Provisioner:    database.ProvisionerTypeEcho,
				StorageMethod:  database.ProvisionerStorageMethodFile,
				Type:           database.ProvisionerJobTypeTemplateVersionImport,
				Input:          must(json.Marshal(provisionerdserver.TemplateVersionImportJob{TemplateVersionID: version.ID})),
			})
			moduleFile := dbgen.File(t, db, database.File{CreatedBy: user.ID, Hash: "modules"})
			err := db.InsertTemplateVersionTerraformValuesByJobID(ctx, database.InsertTemplateVersionTerraformValuesByJobIDParams{
				JobID:             version.JobID,
				CachedPlan:        []byte("{}"),
				CachedModuleFiles: uuid.NullUUID{UUID: moduleFile.ID, Valid: true},
				UpdatedAt:         dbtime.Now(),
			})
			require.NoError(t, err)

			workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
				TemplateID:     template.ID,
				OwnerID:        user.ID,
				OrganizationID: pd.OrganizationID,
			})
			buildID := uuid.New()
			buildJob := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				OrganizationID: pd.OrganizationID,
				InitiatorID:    user.ID,
				Provisioner:    database.ProvisionerTypeEcho,
				StorageMethod:  database.ProvisionerStorageMethodFile,
				FileID:         dbgen.File(t, db, database.File{CreatedBy: user.ID, Hash: "build"}).ID,
				Type:           database.ProvisionerJobTypeWorkspaceBuild,
				Input:          must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{WorkspaceBuildID: buildID})),
				Tags:           pd.Tags,
			})
			_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
				ID:                buildID,
				WorkspaceID:       workspace.ID,
				BuildNumber:       1,
				JobID:             buildJob.ID,
				TemplateVersionID: version.ID,
				Transition:        database.WorkspaceTransitionStart,
				Reason:            database.BuildReasonInitiator,
				InitiatorID:       user.ID,
			})

			job, err := srv.AcquireJob(ctx, nil)
			require.NoError(t, err)

			got := job.GetWorkspaceBuild().GetMetadata().GetTemplateVersionModulesFile()
			if tc.expectModulesFile {
				require.Equal(t, moduleFile.ID.String(), got)
				return
			}
			require.Empty(t, got, "cached modules must not be shipped to the build")
		})
	}
}

func TestUpdateJob(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("NotFound", func(t *testing.T) {
		t.Parallel()
		srv, _, _, _ := setup(t, false, nil)
		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: "hello",
		})
		require.ErrorContains(t, err, "invalid UUID")

		_, err = srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: uuid.NewString(),
		})
		require.ErrorContains(t, err, "no rows in result set")
	})
	t.Run("NotRunning", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, nil)
		user := dbgen.User(t, db, database.User{})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          uuid.New(),
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:            version.JobID,
			Provisioner:   database.ProvisionerTypeEcho,
			StorageMethod: database.ProvisionerStorageMethodFile,
			Type:          database.ProvisionerJobTypeTemplateVersionDryRun,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
				TemplateVersionID: version.ID,
			})),
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_, err = srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.ID.String(),
		})
		require.ErrorContains(t, err, "job isn't running yet")
	})
	// This test prevents runners from updating jobs they don't own!
	t.Run("NotOwner", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, nil)
		user := dbgen.User(t, db, database.User{})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          uuid.New(),
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:            version.JobID,
			Provisioner:   database.ProvisionerTypeEcho,
			StorageMethod: database.ProvisionerStorageMethodFile,
			Type:          database.ProvisionerJobTypeTemplateVersionDryRun,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
				TemplateVersionID: version.ID,
			})),
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			WorkerID: uuid.NullUUID{
				UUID:  uuid.New(),
				Valid: true,
			},
			Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes: database.DefaultProvisionerDaemonJobTypes(),
			StartedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
			OrganizationID:  pd.OrganizationID,
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)
		_, err = srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.ID.String(),
		})
		require.ErrorContains(t, err, "you don't own this job")
	})

	setupJob := func(t *testing.T, db database.Store, srvID, orgID uuid.UUID, tags database.StringMap) (templateVersionID, jobID uuid.UUID) {
		templateVersionID = uuid.New()
		jobID = uuid.New()
		err := db.InTx(func(db database.Store) error {
			user := dbgen.User(t, db, database.User{})
			version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
				ID:             templateVersionID,
				CreatedBy:      user.ID,
				OrganizationID: orgID,
				JobID:          jobID,
			})
			job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
				ID:             version.JobID,
				OrganizationID: orgID,
				Provisioner:    database.ProvisionerTypeEcho,
				Type:           database.ProvisionerJobTypeTemplateVersionImport,
				StorageMethod:  database.ProvisionerStorageMethodFile,
				Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
					TemplateVersionID: version.ID,
				})),
				Tags: tags,
			})
			if err != nil {
				return xerrors.Errorf("insert provisioner job: %w", err)
			}
			_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
				WorkerID: uuid.NullUUID{
					UUID:  srvID,
					Valid: true,
				},
				Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
				JobTypes: database.DefaultProvisionerDaemonJobTypes(),
				StartedAt: sql.NullTime{
					Time:  dbtime.Now(),
					Valid: true,
				},
				OrganizationID:  orgID,
				ProvisionerTags: must(json.Marshal(job.Tags)),
			})
			if err != nil {
				return xerrors.Errorf("acquire provisioner job: %w", err)
			}
			return nil
		}, nil)
		require.NoError(t, err)
		return templateVersionID, jobID
	}

	t.Run("Success", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		_, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)
		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
		})
		require.NoError(t, err)
	})

	t.Run("Logs", func(t *testing.T) {
		t.Parallel()
		srv, db, ps, pd := setup(t, false, &overrides{})
		_, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)

		published := make(chan struct{})

		closeListener, err := ps.Subscribe(provisionersdk.ProvisionerJobLogsNotifyChannel(job), func(_ context.Context, _ []byte) {
			close(published)
		})
		require.NoError(t, err)
		defer closeListener()

		_, err = srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Output: "hi",
			}},
		})
		require.NoError(t, err)

		<-published
	})
	t.Run("Readme", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		templateVersionID, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)
		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId:  job.String(),
			Readme: []byte("# hello world"),
		})
		require.NoError(t, err)

		version, err := db.GetTemplateVersionByID(ctx, templateVersionID)
		require.NoError(t, err)
		require.Equal(t, "# hello world", version.Readme)
	})

	t.Run("TemplateVariables", func(t *testing.T) {
		t.Parallel()

		t.Run("Valid", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			srv, db, _, pd := setup(t, false, &overrides{})
			templateVersionID, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)
			firstTemplateVariable := &sdkproto.TemplateVariable{
				Name:         "first",
				Type:         "string",
				DefaultValue: "default_value",
				Sensitive:    true,
			}
			secondTemplateVariable := &sdkproto.TemplateVariable{
				Name:      "second",
				Type:      "string",
				Required:  true,
				Sensitive: true,
			}
			response, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
				JobId: job.String(),
				TemplateVariables: []*sdkproto.TemplateVariable{
					firstTemplateVariable,
					secondTemplateVariable,
				},
				UserVariableValues: []*sdkproto.VariableValue{
					{
						Name:  "second",
						Value: "foobar",
					},
				},
			})
			require.NoError(t, err)
			require.Len(t, response.VariableValues, 2)

			templateVariables, err := db.GetTemplateVersionVariables(ctx, templateVersionID)
			require.NoError(t, err)
			require.Len(t, templateVariables, 2)
			require.Equal(t, templateVariables[0].Value, firstTemplateVariable.DefaultValue)
			require.Equal(t, templateVariables[1].Value, "foobar")
		})

		t.Run("Missing required value", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			srv, db, _, pd := setup(t, false, &overrides{})
			templateVersionID, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)
			firstTemplateVariable := &sdkproto.TemplateVariable{
				Name:         "first",
				Type:         "string",
				DefaultValue: "default_value",
				Sensitive:    true,
			}
			secondTemplateVariable := &sdkproto.TemplateVariable{
				Name:      "second",
				Type:      "string",
				Required:  true,
				Sensitive: true,
			}
			response, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
				JobId: job.String(),
				TemplateVariables: []*sdkproto.TemplateVariable{
					firstTemplateVariable,
					secondTemplateVariable,
				},
			})
			require.Error(t, err) // required template variables need values
			require.Nil(t, response)

			// Even though there is an error returned, variables are stored in the database
			// to show the schema in the site UI.
			templateVariables, err := db.GetTemplateVersionVariables(ctx, templateVersionID)
			require.NoError(t, err)
			require.Len(t, templateVariables, 2)
			require.Equal(t, templateVariables[0].Value, firstTemplateVariable.DefaultValue)
			require.Equal(t, templateVariables[1].Value, "")
		})
	})

	t.Run("WorkspaceTags", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()

		srv, db, _, pd := setup(t, false, nil)
		templateVersionID, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)
		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			WorkspaceTags: map[string]string{
				"bird": "tweety",
				"cat":  "jinx",
			},
		})
		require.NoError(t, err)

		workspaceTags, err := db.GetTemplateVersionWorkspaceTags(ctx, templateVersionID)
		require.NoError(t, err)
		require.Len(t, workspaceTags, 2)
		require.Equal(t, workspaceTags[0].Key, "bird")
		require.Equal(t, workspaceTags[0].Value, "tweety")
		require.Equal(t, workspaceTags[1].Key, "cat")
		require.Equal(t, workspaceTags[1].Value, "jinx")
	})

	t.Run("LogSizeLimit", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		_, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)

		// Create a log message that exceeds the 1MB limit
		largeOutput := strings.Repeat("a", 1048577) // 1MB + 1 byte

		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Output: largeOutput,
			}},
		})
		require.NoError(t, err) // Should succeed but trigger overflow

		// Verify the overflow flag is set
		jobResult, err := db.GetProvisionerJobByID(ctx, job)
		require.NoError(t, err)
		require.True(t, jobResult.LogsOverflowed)
	})

	t.Run("IncrementalLogSizeOverflow", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		_, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)

		// Send logs that together exceed the limit
		mediumOutput := strings.Repeat("b", 524289) // Half a MB + 1 byte

		// First log - should succeed
		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Output: mediumOutput,
			}},
		})
		require.NoError(t, err)

		// Verify overflow flag not yet set
		jobResult, err := db.GetProvisionerJobByID(ctx, job)
		require.NoError(t, err)
		require.False(t, jobResult.LogsOverflowed)

		// Second log - should trigger overflow
		_, err = srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Output: mediumOutput,
			}},
		})
		require.NoError(t, err)

		// Verify overflow flag is set
		jobResult, err = db.GetProvisionerJobByID(ctx, job)
		require.NoError(t, err)
		require.True(t, jobResult.LogsOverflowed)
	})

	t.Run("LogSizeTracking", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		_, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)

		logOutput := "test log message"
		expectedSize := int32(len(logOutput)) // #nosec G115 - Log length is 16.

		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Output: logOutput,
			}},
		})
		require.NoError(t, err)

		// Verify the logs_length is correctly tracked
		jobResult, err := db.GetProvisionerJobByID(ctx, job)
		require.NoError(t, err)
		require.Equal(t, expectedSize, jobResult.LogsLength)
		require.False(t, jobResult.LogsOverflowed)
	})

	t.Run("LogOverflowStopsProcessing", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		_, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)

		// First: trigger overflow
		largeOutput := strings.Repeat("a", 1048577) // 1MB + 1 byte
		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Output: largeOutput,
			}},
		})
		require.NoError(t, err)

		// Get the initial log count
		initialLogs, err := db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{
			JobID:        job,
			CreatedAfter: -1,
		})
		require.NoError(t, err)
		initialCount := len(initialLogs)

		// Second: try to send more logs - should be ignored
		_, err = srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Output: "this should be ignored",
			}},
		})
		require.NoError(t, err)

		// Verify no new logs were added
		finalLogs, err := db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{
			JobID:        job,
			CreatedAfter: -1,
		})
		require.NoError(t, err)
		require.Equal(t, initialCount, len(finalLogs))
	})

	t.Run("LogWithNULCharacter", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name           string
			stage          string
			output         string
			wantStage      string
			wantOutput     string
			wantLogsLength int32
		}{
			{
				name:           "Output",
				stage:          "Planning",
				output:         "one\x00two",
				wantStage:      "Planning",
				wantOutput:     "one❌two",
				wantLogsLength: 9,
			},
			{
				name:           "Stage",
				stage:          "Plan\x00ning",
				output:         "one two",
				wantStage:      "Plan❌ning",
				wantOutput:     "one two",
				wantLogsLength: 7,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				srv, db, _, pd := setup(t, false, &overrides{})
				_, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)
				ctx := testutil.Context(t, testutil.WaitMedium)

				// The job is canceled while its provisioner still runs it.
				err := db.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
					ID:          job,
					CanceledAt:  sql.NullTime{Time: dbtime.Now(), Valid: true},
					CompletedAt: sql.NullTime{},
				})
				require.NoError(t, err)

				response, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
					JobId: job.String(),
					Logs: []*proto.Log{{
						Source: proto.LogSource_PROVISIONER,
						Level:  sdkproto.LogLevel_INFO,
						Stage:  tc.stage,
						Output: tc.output,
					}},
				})
				require.NoError(t, err)
				require.True(t, response.Canceled)

				logs, err := db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{
					JobID:        job,
					CreatedAfter: -1,
				})
				require.NoError(t, err)
				require.Len(t, logs, 1)
				require.Equal(t, tc.wantStage, logs[0].Stage)
				require.Equal(t, tc.wantOutput, logs[0].Output)

				jobResult, err := db.GetProvisionerJobByID(ctx, job)
				require.NoError(t, err)
				require.Equal(t, tc.wantLogsLength, jobResult.LogsLength)
			})
		}
	})

	// A line that fits as it was sent, and not as it is stored, ends the
	// job's logs as any line that does not fit.
	t.Run("LogWithNULCharactersOverTheLimit", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		_, job := setupJob(t, db, pd.ID, pd.OrganizationID, pd.Tags)
		ctx := testutil.Context(t, testutil.WaitMedium)

		// A NUL character is one byte as it is sent and three as it is
		// stored.
		_, err := srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: job.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Output: strings.Repeat("\x00", 400_000),
			}},
		})
		require.NoError(t, err)

		jobResult, err := db.GetProvisionerJobByID(ctx, job)
		require.NoError(t, err)
		require.True(t, jobResult.LogsOverflowed)
		logs, err := db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{
			JobID:        job,
			CreatedAfter: -1,
		})
		require.NoError(t, err)
		require.Len(t, logs, 1)
		require.Equal(t, database.LogLevelWarn, logs[0].Level)
		require.Contains(t, logs[0].Output, "Provisioner logs exceeded the max size of 1MB")
	})
}

func TestFailJob(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("NotFound", func(t *testing.T) {
		t.Parallel()
		srv, _, _, _ := setup(t, false, nil)
		_, err := srv.FailJob(ctx, &proto.FailedJob{
			JobId: "hello",
		})
		require.ErrorContains(t, err, "invalid UUID")

		_, err = srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: uuid.NewString(),
		})
		require.ErrorContains(t, err, "no rows in result set")
	})
	// This test prevents runners from updating jobs they don't own!
	t.Run("NotOwner", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, nil)
		user := dbgen.User(t, db, database.User{})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          uuid.New(),
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:            version.JobID,
			Provisioner:   database.ProvisionerTypeEcho,
			StorageMethod: database.ProvisionerStorageMethodFile,
			Type:          database.ProvisionerJobTypeTemplateVersionImport,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
				TemplateVersionID: version.ID,
			})),
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			WorkerID: uuid.NullUUID{
				UUID:  uuid.New(),
				Valid: true,
			},
			Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes: database.DefaultProvisionerDaemonJobTypes(),
			StartedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
			OrganizationID:  pd.OrganizationID,
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)
		_, err = srv.FailJob(ctx, &proto.FailedJob{
			JobId: job.ID.String(),
		})
		require.ErrorContains(t, err, "you don't own this job")
	})
	t.Run("AlreadyCompleted", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, nil)
		user := dbgen.User(t, db, database.User{})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          uuid.New(),
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:            version.JobID,
			Provisioner:   database.ProvisionerTypeEcho,
			Type:          database.ProvisionerJobTypeTemplateVersionImport,
			StorageMethod: database.ProvisionerStorageMethodFile,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
				TemplateVersionID: version.ID,
			})),
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			WorkerID: uuid.NullUUID{
				UUID:  pd.ID,
				Valid: true,
			},
			Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes: database.DefaultProvisionerDaemonJobTypes(),
			StartedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
			OrganizationID:  pd.OrganizationID,
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)
		err = db.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID: job.ID,
			CompletedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
		})
		require.NoError(t, err)
		_, err = srv.FailJob(ctx, &proto.FailedJob{
			JobId: job.ID.String(),
		})
		require.ErrorContains(t, err, "job already completed")
	})
	t.Run("WorkspaceBuild", func(t *testing.T) {
		t.Parallel()
		auditor := audit.NewMock()
		srv, db, ps, pd := setup(t, false, &overrides{
			auditor: auditor,
		})
		org := dbgen.Organization(t, db, database.Organization{})
		u := dbgen.User(t, db, database.User{})
		tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      u.ID,
			OrganizationID: org.ID,
		})
		tpl := dbgen.Template(t, db, database.Template{
			OrganizationID:  org.ID,
			CreatedBy:       u.ID,
			ActiveVersionID: tv.ID,
		})
		workspace, err := db.InsertWorkspace(ctx, database.InsertWorkspaceParams{
			ID:               uuid.New(),
			AutomaticUpdates: database.AutomaticUpdatesNever,
			OrganizationID:   org.ID,
			TemplateID:       tpl.ID,
			OwnerID:          u.ID,
		})
		require.NoError(t, err)
		buildID := uuid.New()
		input, err := json.Marshal(provisionerdserver.WorkspaceProvisionJob{
			WorkspaceBuildID: buildID,
		})
		require.NoError(t, err)

		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:             uuid.New(),
			Input:          input,
			InitiatorID:    workspace.OwnerID,
			OrganizationID: pd.OrganizationID,
			Provisioner:    database.ProvisionerTypeEcho,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			StorageMethod:  database.ProvisionerStorageMethodFile,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		err = db.InsertWorkspaceBuild(ctx, database.InsertWorkspaceBuildParams{
			ID:                buildID,
			WorkspaceID:       workspace.ID,
			InitiatorID:       workspace.OwnerID,
			TemplateVersionID: tpl.ActiveVersionID,
			Transition:        database.WorkspaceTransitionStart,
			Reason:            database.BuildReasonInitiator,
			JobID:             job.ID,
		})
		require.NoError(t, err)

		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			WorkerID: uuid.NullUUID{
				UUID:  pd.ID,
				Valid: true,
			},
			Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes: database.DefaultProvisionerDaemonJobTypes(),
			StartedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
			OrganizationID:  pd.OrganizationID,
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)

		publishedWorkspace := make(chan struct{})
		closeWorkspaceSubscribe, err := ps.SubscribeWithErr(wspubsub.WorkspaceEventChannel(workspace.OwnerID),
			wspubsub.HandleWorkspaceEvent(
				func(_ context.Context, e wspubsub.WorkspaceEvent, err error) {
					if err != nil {
						return
					}
					if e.Kind == wspubsub.WorkspaceEventKindStateChange && e.WorkspaceID == workspace.ID {
						close(publishedWorkspace)
					}
				}))
		require.NoError(t, err)
		defer closeWorkspaceSubscribe()
		publishedLogs := make(chan struct{})
		closeLogsSubscribe, err := ps.Subscribe(provisionersdk.ProvisionerJobLogsNotifyChannel(job.ID), func(_ context.Context, _ []byte) {
			close(publishedLogs)
		})
		require.NoError(t, err)
		defer closeLogsSubscribe()

		auditor.ResetLogs()
		_, err = srv.FailJob(ctx, &proto.FailedJob{
			JobId: job.ID.String(),
			Type: &proto.FailedJob_WorkspaceBuild_{
				WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{
					State: []byte("some state"),
				},
			},
		})
		require.NoError(t, err)
		<-publishedWorkspace
		<-publishedLogs
		build, err := db.GetWorkspaceBuildByID(ctx, buildID)
		require.NoError(t, err)
		provisionerStateRow, err := db.GetWorkspaceBuildProvisionerStateByID(ctx, build.ID)
		require.NoError(t, err)
		require.Equal(t, "some state", string(provisionerStateRow.ProvisionerState))
		require.Len(t, auditor.AuditLogs(), 1)

		// Assert that the workspace_id field get populated
		var additionalFields audit.AdditionalFields
		err = json.Unmarshal(auditor.AuditLogs()[0].AdditionalFields, &additionalFields)
		require.NoError(t, err)
		require.Equal(t, workspace.ID, additionalFields.WorkspaceID)
	})
}

func TestCompleteJob(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("NotFound", func(t *testing.T) {
		t.Parallel()
		srv, _, _, _ := setup(t, false, nil)
		_, err := srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: "hello",
		})
		require.ErrorContains(t, err, "invalid UUID")

		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: uuid.NewString(),
		})
		require.ErrorContains(t, err, "no rows in result set")
	})
	// This test prevents runners from updating jobs they don't own!
	t.Run("NotOwner", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, nil)
		user := dbgen.User(t, db, database.User{})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          uuid.New(),
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:             version.JobID,
			Provisioner:    database.ProvisionerTypeEcho,
			StorageMethod:  database.ProvisionerStorageMethodFile,
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
			OrganizationID: pd.OrganizationID,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
				TemplateVersionID: version.ID,
			})),
			Tags: pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID: pd.OrganizationID,
			WorkerID: uuid.NullUUID{
				UUID:  uuid.New(),
				Valid: true,
			},
			Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes: database.DefaultProvisionerDaemonJobTypes(),
			StartedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)
		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: job.ID.String(),
		})
		require.ErrorContains(t, err, "you don't own this job")
	})

	// Identical module archives share one files row. Imports that complete
	// at the same time with the same archive must all succeed instead of
	// racing on the unique hash constraint.
	t.Run("TemplateImportConcurrentModuleFiles", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		srv, db, _, pd := setup(t, false, &overrides{})
		user := dbgen.User(t, db, database.User{})

		const imports = 10
		versionIDs := make([]uuid.UUID, imports)
		jobIDs := make([]uuid.UUID, imports)
		for i := range imports {
			version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
				CreatedBy:      user.ID,
				OrganizationID: pd.OrganizationID,
				JobID:          uuid.New(),
			})
			job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
				ID:             version.JobID,
				OrganizationID: pd.OrganizationID,
				Provisioner:    database.ProvisionerTypeEcho,
				Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
					TemplateVersionID: version.ID,
				})),
				StorageMethod: database.ProvisionerStorageMethodFile,
				Type:          database.ProvisionerJobTypeTemplateVersionImport,
				Tags:          pd.Tags,
			})
			require.NoError(t, err)
			// Acquire each job before inserting the next so the daemon
			// acquires exactly this job.
			acquired, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
				OrganizationID:  pd.OrganizationID,
				WorkerID:        uuid.NullUUID{UUID: pd.ID, Valid: true},
				Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
				JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
				ProvisionerTags: must(json.Marshal(job.Tags)),
				StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
			})
			require.NoError(t, err)
			require.Equal(t, job.ID, acquired.ID)
			versionIDs[i] = version.ID
			jobIDs[i] = job.ID
		}

		moduleFiles := []byte("identical module archive")
		start := make(chan struct{})
		var eg errgroup.Group
		for _, jobID := range jobIDs {
			eg.Go(func() error {
				<-start
				_, err := srv.CompleteJob(ctx, &proto.CompletedJob{
					JobId: jobID.String(),
					Type: &proto.CompletedJob_TemplateImport_{
						TemplateImport: &proto.CompletedJob_TemplateImport{
							ModuleFiles: moduleFiles,
						},
					},
				})
				return err
			})
		}
		close(start)
		require.NoError(t, eg.Wait())

		var fileIDs []uuid.UUID
		for _, versionID := range versionIDs {
			values, err := db.GetTemplateVersionTerraformValues(ctx, versionID)
			require.NoError(t, err)
			require.True(t, values.CachedModuleFiles.Valid)
			fileIDs = append(fileIDs, values.CachedModuleFiles.UUID)
		}
		for _, fileID := range fileIDs {
			require.Equal(t, fileIDs[0], fileID, "all imports should share one module archive")
		}
	})

	// Test for verifying transaction behavior on the extracted methods
	t.Run("TransactionBehavior", func(t *testing.T) {
		t.Parallel()
		// Test TemplateImport transaction
		t.Run("TemplateImportTransaction", func(t *testing.T) {
			t.Parallel()
			srv, db, _, pd := setup(t, false, &overrides{})
			jobID := uuid.New()
			versionID := uuid.New()
			user := dbgen.User(t, db, database.User{})
			err := db.InsertTemplateVersion(ctx, database.InsertTemplateVersionParams{
				CreatedBy:      user.ID,
				ID:             versionID,
				JobID:          jobID,
				OrganizationID: pd.OrganizationID,
			})
			require.NoError(t, err)
			job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
				OrganizationID: pd.OrganizationID,
				ID:             jobID,
				Provisioner:    database.ProvisionerTypeEcho,
				Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
					TemplateVersionID: versionID,
				})),
				StorageMethod: database.ProvisionerStorageMethodFile,
				Type:          database.ProvisionerJobTypeTemplateVersionImport,
				Tags:          pd.Tags,
			})
			require.NoError(t, err)
			_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
				OrganizationID: pd.OrganizationID,
				WorkerID: uuid.NullUUID{
					UUID:  pd.ID,
					Valid: true,
				},
				Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
				JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
				ProvisionerTags: must(json.Marshal(job.Tags)),
				StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
			})
			require.NoError(t, err)

			_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
				JobId: job.ID.String(),
				Type: &proto.CompletedJob_TemplateImport_{
					TemplateImport: &proto.CompletedJob_TemplateImport{
						StartResources: []*sdkproto.Resource{{
							Name: "test-resource",
							Type: "aws_instance",
						}},
						Plan: []byte(`{"configuration":{"root_module":{"resources":[
							{"mode":"data","type":"coder_script_order","expressions":{"rule":[{},{}]}},
							{"mode":"data","type":"coder_script_order","expressions":{"rule":[{}]}}
						]}}}`),
					},
				},
			})
			require.NoError(t, err)

			// Verify job was marked as completed
			completedJob, err := db.GetProvisionerJobByID(ctx, job.ID)
			require.NoError(t, err)
			require.True(t, completedJob.CompletedAt.Valid, "Job should be marked as completed")

			// Verify resources were created
			resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
			require.NoError(t, err)
			require.Len(t, resources, 1, "Expected one resource to be created")
			require.Equal(t, "test-resource", resources[0].Name)

			// Verify script-order counts were persisted.
			version, err := db.GetTemplateVersionByID(ctx, versionID)
			require.NoError(t, err)
			require.Equal(t, int32(2), version.ScriptOrderDataSourceCount)
			require.Equal(t, int32(3), version.ScriptOrderRuleCount)
		})

		// Test TemplateDryRun transaction
		t.Run("TemplateDryRunTransaction", func(t *testing.T) {
			t.Parallel()
			srv, db, _, pd := setup(t, false, &overrides{})
			org := dbgen.Organization(t, db, database.Organization{})
			user := dbgen.User(t, db, database.User{})
			version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
				CreatedBy:      user.ID,
				OrganizationID: org.ID,
				JobID:          uuid.New(),
			})
			job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
				ID:             uuid.New(),
				OrganizationID: org.ID,
				Provisioner:    database.ProvisionerTypeEcho,
				Type:           database.ProvisionerJobTypeTemplateVersionDryRun,
				StorageMethod:  database.ProvisionerStorageMethodFile,
				Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
					TemplateVersionID: version.ID,
				})),
				Tags: pd.Tags,
			})
			require.NoError(t, err)
			_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
				WorkerID: uuid.NullUUID{
					UUID:  pd.ID,
					Valid: true,
				},
				OrganizationID:  org.ID,
				Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
				JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
				ProvisionerTags: must(json.Marshal(job.Tags)),
				StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
			})
			require.NoError(t, err)

			_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
				JobId: job.ID.String(),
				Type: &proto.CompletedJob_TemplateDryRun_{
					TemplateDryRun: &proto.CompletedJob_TemplateDryRun{
						Resources: []*sdkproto.Resource{{
							Name: "test-dry-run-resource",
							Type: "aws_instance",
						}},
					},
				},
			})
			require.NoError(t, err)

			// Verify job was marked as completed
			completedJob, err := db.GetProvisionerJobByID(ctx, job.ID)
			require.NoError(t, err)
			require.True(t, completedJob.CompletedAt.Valid, "Job should be marked as completed")

			// Verify resources were created
			resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
			require.NoError(t, err)
			require.Len(t, resources, 1, "Expected one resource to be created")
			require.Equal(t, "test-dry-run-resource", resources[0].Name)
		})

		// Test WorkspaceBuild transaction
		t.Run("WorkspaceBuildTransaction", func(t *testing.T) {
			t.Parallel()
			srv, db, ps, pd := setup(t, false, &overrides{})

			// Create test data
			user := dbgen.User(t, db, database.User{})
			template := dbgen.Template(t, db, database.Template{
				Name:           "template",
				CreatedBy:      user.ID,
				Provisioner:    database.ProvisionerTypeEcho,
				OrganizationID: pd.OrganizationID,
			})
			file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
			workspaceTable := dbgen.Workspace(t, db, database.WorkspaceTable{
				TemplateID:     template.ID,
				OwnerID:        user.ID,
				OrganizationID: pd.OrganizationID,
			})
			version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
				OrganizationID: pd.OrganizationID,
				CreatedBy:      user.ID,
				TemplateID: uuid.NullUUID{
					UUID:  template.ID,
					Valid: true,
				},
				JobID: uuid.New(),
			})
			wsBuildID := uuid.New()
			job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				ID:          uuid.New(),
				FileID:      file.ID,
				InitiatorID: user.ID,
				Type:        database.ProvisionerJobTypeWorkspaceBuild,
				Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
					WorkspaceBuildID: wsBuildID,
				})),
				OrganizationID: pd.OrganizationID,
			})
			_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
				ID:                wsBuildID,
				JobID:             job.ID,
				WorkspaceID:       workspaceTable.ID,
				TemplateVersionID: version.ID,
				Transition:        database.WorkspaceTransitionStart,
				Reason:            database.BuildReasonInitiator,
			})
			_, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
				OrganizationID: pd.OrganizationID,
				WorkerID: uuid.NullUUID{
					UUID:  pd.ID,
					Valid: true,
				},
				Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
				JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
				ProvisionerTags: must(json.Marshal(job.Tags)),
				StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
			})
			require.NoError(t, err)

			// Add a published channel to make sure the workspace event is sent
			publishedWorkspace := make(chan struct{})
			closeWorkspaceSubscribe, err := ps.SubscribeWithErr(wspubsub.WorkspaceEventChannel(workspaceTable.OwnerID),
				wspubsub.HandleWorkspaceEvent(
					func(_ context.Context, e wspubsub.WorkspaceEvent, err error) {
						if err != nil {
							return
						}
						if e.Kind == wspubsub.WorkspaceEventKindStateChange && e.WorkspaceID == workspaceTable.ID {
							close(publishedWorkspace)
						}
					}))
			require.NoError(t, err)
			defer closeWorkspaceSubscribe()

			// The actual test
			_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
				JobId: job.ID.String(),
				Type: &proto.CompletedJob_WorkspaceBuild_{
					WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
						State: []byte{},
						Resources: []*sdkproto.Resource{{
							Name: "test-workspace-resource",
							Type: "aws_instance",
						}},
						Timings: []*sdkproto.Timing{
							{
								Stage:    "init",
								Source:   "test-source",
								Resource: "test-resource",
								Action:   "test-action",
								Start:    timestamppb.Now(),
								End:      timestamppb.Now(),
							},
							{
								Stage:    "plan",
								Source:   "test-source2",
								Resource: "test-resource2",
								Action:   "test-action2",
								// Start and End are omitted.
							},
							{
								Stage:    "test3",
								Source:   "test-source3",
								Resource: "test-resource3",
								Action:   "test-action3",
								Start:    timestamppb.Now(),
								End:      nil,
							},
							{
								Stage:    "test3",
								Source:   "test-source3",
								Resource: "test-resource3",
								Action:   "test-action3",
								Start:    nil,
								End:      timestamppb.Now(),
							},
							{
								Stage:    "test4",
								Source:   "test-source4",
								Resource: "test-resource4",
								Action:   "test-action4",
								Start:    timestamppb.New(time.Time{}),
								End:      timestamppb.Now(),
							},
							{
								Stage:    "test5",
								Source:   "test-source5",
								Resource: "test-resource5",
								Action:   "test-action5",
								Start:    timestamppb.Now(),
								End:      timestamppb.New(time.Time{}),
							},
							nil, // nil timing should be ignored
						},
					},
				},
			})
			require.NoError(t, err)

			// Wait for workspace notification
			select {
			case <-publishedWorkspace:
				// Success
			case <-time.After(testutil.WaitShort):
				t.Fatal("Workspace event not published")
			}

			// Verify job was marked as completed
			completedJob, err := db.GetProvisionerJobByID(ctx, job.ID)
			require.NoError(t, err)
			require.True(t, completedJob.CompletedAt.Valid, "Job should be marked as completed")

			// Verify resources were created
			resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
			require.NoError(t, err)
			require.Len(t, resources, 1, "Expected one resource to be created")
			require.Equal(t, "test-workspace-resource", resources[0].Name)

			// Verify timings were recorded
			timings, err := db.GetProvisionerJobTimingsByJobID(ctx, job.ID)
			require.NoError(t, err)
			require.Len(t, timings, 1, "Expected one timing entry to be created")
			require.Equal(t, "init", string(timings[0].Stage), "Timing stage should match what was sent")
		})
	})

	t.Run("WorkspaceBuild_BadFormType", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		jobID := uuid.New()
		user := dbgen.User(t, db, database.User{})
		tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          jobID,
		})
		template := dbgen.Template(t, db, database.Template{
			CreatedBy:       user.ID,
			OrganizationID:  pd.OrganizationID,
			ActiveVersionID: tv.ID,
		})
		err := db.UpdateTemplateVersionByID(ctx, database.UpdateTemplateVersionByIDParams{
			ID: tv.ID,
			TemplateID: uuid.NullUUID{
				UUID:  template.ID,
				Valid: true,
			},
			UpdatedAt: dbtime.Now(),
			Name:      tv.Name,
			Message:   tv.Message,
		})
		require.NoError(t, err)
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: pd.OrganizationID,
			TemplateID:     template.ID,
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:             jobID,
			Provisioner:    database.ProvisionerTypeEcho,
			Input:          json.RawMessage("{}"),
			StorageMethod:  database.ProvisionerStorageMethodFile,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: tv.ID,
			InitiatorID:       user.ID,
			JobID:             jobID,
		})
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID: pd.OrganizationID,
			WorkerID: uuid.NullUUID{
				UUID:  pd.ID,
				Valid: true,
			},
			Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
			ProvisionerTags: must(json.Marshal(job.Tags)),
			StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
		})
		require.NoError(t, err)

		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: job.ID.String(),
			Type: &proto.CompletedJob_TemplateImport_{
				TemplateImport: &proto.CompletedJob_TemplateImport{
					StartResources: []*sdkproto.Resource{{
						Name: "hello",
						Type: "aws_instance",
					}},
					StopResources: []*sdkproto.Resource{},
					RichParameters: []*sdkproto.RichParameter{
						{
							Name:     "parameter",
							Type:     "string",
							FormType: -1,
						},
					},
					Plan: []byte("{}"),
				},
			},
		})
		require.Error(t, err)
		require.ErrorContains(t, err, "unsupported form type")
	})

	t.Run("TemplateImport_MissingGitAuth", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		jobID := uuid.New()
		versionID := uuid.New()
		user := dbgen.User(t, db, database.User{})
		err := db.InsertTemplateVersion(ctx, database.InsertTemplateVersionParams{
			CreatedBy:      user.ID,
			ID:             versionID,
			JobID:          jobID,
			OrganizationID: pd.OrganizationID,
		})
		require.NoError(t, err)
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:          jobID,
			Provisioner: database.ProvisionerTypeEcho,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
				TemplateVersionID: versionID,
			})),
			StorageMethod:  database.ProvisionerStorageMethodFile,
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID: pd.OrganizationID,
			WorkerID: uuid.NullUUID{
				UUID:  pd.ID,
				Valid: true,
			},
			Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes: database.DefaultProvisionerDaemonJobTypes(),
			StartedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)
		completeJob := func() {
			_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
				JobId: job.ID.String(),
				Type: &proto.CompletedJob_TemplateImport_{
					TemplateImport: &proto.CompletedJob_TemplateImport{
						StartResources: []*sdkproto.Resource{{
							Name: "hello",
							Type: "aws_instance",
						}},
						StopResources: []*sdkproto.Resource{},
						ExternalAuthProviders: []*sdkproto.ExternalAuthProviderResource{{
							Id: "github",
						}},
						Plan: []byte("{}"),
					},
				},
			})
			require.NoError(t, err)
		}
		completeJob()
		job, err = db.GetProvisionerJobByID(ctx, job.ID)
		require.NoError(t, err)
		require.Contains(t, job.Error.String, `external auth provider "github" is not configured`)
	})

	t.Run("TemplateImport_WithGitAuth", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{
			externalAuthConfigs: []*externalauth.Config{{
				ID: "github",
			}},
		})
		jobID := uuid.New()
		versionID := uuid.New()
		user := dbgen.User(t, db, database.User{})
		err := db.InsertTemplateVersion(ctx, database.InsertTemplateVersionParams{
			ID:             versionID,
			CreatedBy:      user.ID,
			JobID:          jobID,
			OrganizationID: pd.OrganizationID,
		})
		require.NoError(t, err)
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			OrganizationID: pd.OrganizationID,
			ID:             jobID,
			Provisioner:    database.ProvisionerTypeEcho,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
				TemplateVersionID: versionID,
			})),
			StorageMethod: database.ProvisionerStorageMethodFile,
			Type:          database.ProvisionerJobTypeTemplateVersionImport,
			Tags:          pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID: pd.OrganizationID,
			WorkerID: uuid.NullUUID{
				UUID:  pd.ID,
				Valid: true,
			},
			Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes: database.DefaultProvisionerDaemonJobTypes(),
			StartedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)
		completeJob := func() {
			_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
				JobId: job.ID.String(),
				Type: &proto.CompletedJob_TemplateImport_{
					TemplateImport: &proto.CompletedJob_TemplateImport{
						StartResources: []*sdkproto.Resource{{
							Name: "hello",
							Type: "aws_instance",
						}},
						StopResources:         []*sdkproto.Resource{},
						ExternalAuthProviders: []*sdkproto.ExternalAuthProviderResource{{Id: "github"}},
						Plan:                  []byte("{}"),
					},
				},
			})
			require.NoError(t, err)
		}
		completeJob()
		job, err = db.GetProvisionerJobByID(ctx, job.ID)
		require.NoError(t, err)
		require.False(t, job.Error.Valid)
	})

	t.Run("WorkspaceBuild", func(t *testing.T) {
		t.Parallel()

		now := time.Now()

		// NOTE: if you're looking for more in-depth deadline/max_deadline
		// calculation testing, see the schedule package. The provsiionerdserver
		// package calls `schedule.CalculateAutostop()` to generate the deadline
		// and max_deadline.

		// Wednesday the 8th of February 2023 at midnight. This date was
		// specifically chosen as it doesn't fall on a applicable week for both
		// fortnightly and triweekly autostop requirements.
		wednesdayMidnightUTC := time.Date(2023, 2, 8, 0, 0, 0, 0, time.UTC)

		sydneyQuietHours := "CRON_TZ=Australia/Sydney 0 0 * * *"
		sydneyLoc, err := time.LoadLocation("Australia/Sydney")
		require.NoError(t, err)
		// 12am on Saturday the 11th of February 2023 in Sydney.
		saturdayMidnightSydney := time.Date(2023, 2, 11, 0, 0, 0, 0, sydneyLoc)

		t.Log("now", now)
		t.Log("wednesdayMidnightUTC", wednesdayMidnightUTC)
		t.Log("saturdayMidnightSydney", saturdayMidnightSydney)

		cases := []struct {
			name         string
			now          time.Time
			workspaceTTL time.Duration
			transition   database.WorkspaceTransition

			// These fields are only used when testing max deadline.
			userQuietHoursSchedule      string
			templateAutostopRequirement schedule.TemplateAutostopRequirement

			expectedDeadline    time.Time
			expectedMaxDeadline time.Time
		}{
			{
				name:                        "OK",
				now:                         now,
				templateAutostopRequirement: schedule.TemplateAutostopRequirement{},
				workspaceTTL:                0,
				transition:                  database.WorkspaceTransitionStart,
				expectedDeadline:            time.Time{},
				expectedMaxDeadline:         time.Time{},
			},
			{
				name:                        "Delete",
				now:                         now,
				templateAutostopRequirement: schedule.TemplateAutostopRequirement{},
				workspaceTTL:                0,
				transition:                  database.WorkspaceTransitionDelete,
				expectedDeadline:            time.Time{},
				expectedMaxDeadline:         time.Time{},
			},
			{
				name:                        "WorkspaceTTL",
				now:                         now,
				templateAutostopRequirement: schedule.TemplateAutostopRequirement{},
				workspaceTTL:                time.Hour,
				transition:                  database.WorkspaceTransitionStart,
				expectedDeadline:            now.Add(time.Hour),
				expectedMaxDeadline:         time.Time{},
			},
			{
				name:                   "TemplateAutostopRequirement",
				now:                    wednesdayMidnightUTC,
				userQuietHoursSchedule: sydneyQuietHours,
				templateAutostopRequirement: schedule.TemplateAutostopRequirement{
					DaysOfWeek: 0b00100000, // Saturday
					Weeks:      0,          // weekly
				},
				workspaceTTL: 0,
				transition:   database.WorkspaceTransitionStart,
				// expectedDeadline is copied from expectedMaxDeadline.
				expectedMaxDeadline: saturdayMidnightSydney.In(time.UTC),
			},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				// Simulate the given time starting from now.
				require.False(t, c.now.IsZero())
				clock := quartz.NewMock(t)
				clock.Set(c.now)
				tss := &atomic.Pointer[schedule.TemplateScheduleStore]{}
				uqhss := &atomic.Pointer[schedule.UserQuietHoursScheduleStore]{}
				auditor := audit.NewMock()
				srv, db, ps, pd := setup(t, false, &overrides{
					clock:                       clock,
					templateScheduleStore:       tss,
					userQuietHoursScheduleStore: uqhss,
					auditor:                     auditor,
				})

				var templateScheduleStore schedule.TemplateScheduleStore = schedule.MockTemplateScheduleStore{
					GetFn: func(_ context.Context, _ database.Store, _ uuid.UUID) (schedule.TemplateScheduleOptions, error) {
						return schedule.TemplateScheduleOptions{
							UserAutostartEnabled: false,
							UserAutostopEnabled:  true,
							DefaultTTL:           0,
							AutostopRequirement:  c.templateAutostopRequirement,
						}, nil
					},
				}
				tss.Store(&templateScheduleStore)

				var userQuietHoursScheduleStore schedule.UserQuietHoursScheduleStore = schedule.MockUserQuietHoursScheduleStore{
					GetFn: func(_ context.Context, _ database.Store, _ uuid.UUID) (schedule.UserQuietHoursScheduleOptions, error) {
						if c.userQuietHoursSchedule == "" {
							return schedule.UserQuietHoursScheduleOptions{
								Schedule: nil,
							}, nil
						}

						sched, err := cron.Daily(c.userQuietHoursSchedule)
						if !assert.NoError(t, err) {
							return schedule.UserQuietHoursScheduleOptions{}, err
						}

						return schedule.UserQuietHoursScheduleOptions{
							Schedule: sched,
							UserSet:  false,
						}, nil
					},
				}
				uqhss.Store(&userQuietHoursScheduleStore)

				user := dbgen.User(t, db, database.User{
					QuietHoursSchedule: c.userQuietHoursSchedule,
				})
				template := dbgen.Template(t, db, database.Template{
					CreatedBy:      user.ID,
					Name:           "template",
					Provisioner:    database.ProvisionerTypeEcho,
					OrganizationID: pd.OrganizationID,
				})
				err := db.UpdateTemplateScheduleByID(ctx, database.UpdateTemplateScheduleByIDParams{
					ID:                            template.ID,
					UpdatedAt:                     dbtime.Now(),
					AllowUserAutostart:            false,
					AllowUserAutostop:             true,
					DefaultTTL:                    0,
					AutostopRequirementDaysOfWeek: int16(c.templateAutostopRequirement.DaysOfWeek),
					AutostopRequirementWeeks:      c.templateAutostopRequirement.Weeks,
				})
				require.NoError(t, err)
				template, err = db.GetTemplateByID(ctx, template.ID)
				require.NoError(t, err)
				file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
				workspaceTTL := sql.NullInt64{}
				if c.workspaceTTL != 0 {
					workspaceTTL = sql.NullInt64{
						Int64: int64(c.workspaceTTL),
						Valid: true,
					}
				}
				workspaceTable := dbgen.Workspace(t, db, database.WorkspaceTable{
					TemplateID:     template.ID,
					Ttl:            workspaceTTL,
					OwnerID:        user.ID,
					OrganizationID: pd.OrganizationID,
				})
				version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
					CreatedBy:      user.ID,
					OrganizationID: pd.OrganizationID,
					TemplateID: uuid.NullUUID{
						UUID:  template.ID,
						Valid: true,
					},
					JobID: uuid.New(),
				})
				buildID := uuid.New()
				job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
					FileID:      file.ID,
					InitiatorID: user.ID,
					Type:        database.ProvisionerJobTypeWorkspaceBuild,
					Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
						WorkspaceBuildID: buildID,
					})),
					OrganizationID: pd.OrganizationID,
				})
				build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
					ID:                buildID,
					JobID:             job.ID,
					WorkspaceID:       workspaceTable.ID,
					InitiatorID:       user.ID,
					TemplateVersionID: version.ID,
					Transition:        c.transition,
					Reason:            database.BuildReasonInitiator,
				})
				_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
					OrganizationID: pd.OrganizationID,
					WorkerID: uuid.NullUUID{
						UUID:  pd.ID,
						Valid: true,
					},
					Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
					JobTypes: database.DefaultProvisionerDaemonJobTypes(),
					StartedAt: sql.NullTime{
						Time:  c.now,
						Valid: true,
					},
					ProvisionerTags: must(json.Marshal(job.Tags)),
				})
				require.NoError(t, err)

				publishedWorkspace := make(chan struct{})
				closeWorkspaceSubscribe, err := ps.SubscribeWithErr(wspubsub.WorkspaceEventChannel(workspaceTable.OwnerID),
					wspubsub.HandleWorkspaceEvent(
						func(_ context.Context, e wspubsub.WorkspaceEvent, err error) {
							if err != nil {
								return
							}
							if e.Kind == wspubsub.WorkspaceEventKindStateChange && e.WorkspaceID == workspaceTable.ID {
								close(publishedWorkspace)
							}
						}))
				require.NoError(t, err)
				defer closeWorkspaceSubscribe()
				publishedLogs := make(chan struct{})
				closeLogsSubscribe, err := ps.Subscribe(provisionersdk.ProvisionerJobLogsNotifyChannel(job.ID), func(_ context.Context, _ []byte) {
					close(publishedLogs)
				})
				require.NoError(t, err)
				defer closeLogsSubscribe()

				_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
					JobId: job.ID.String(),
					Type: &proto.CompletedJob_WorkspaceBuild_{
						WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
							State: []byte{},
							Resources: []*sdkproto.Resource{{
								Name: "example",
								Type: "aws_instance",
							}},
						},
					},
				})
				require.NoError(t, err)

				<-publishedWorkspace
				<-publishedLogs

				workspace, err := db.GetWorkspaceByID(ctx, workspaceTable.ID)
				require.NoError(t, err)
				require.Equal(t, c.transition == database.WorkspaceTransitionDelete, workspace.Deleted)

				workspaceBuild, err := db.GetWorkspaceBuildByID(ctx, build.ID)
				require.NoError(t, err)

				// If the max deadline is set, the deadline should also be set.
				// Default to the max deadline if the deadline is not set.
				if c.expectedDeadline.IsZero() {
					c.expectedDeadline = c.expectedMaxDeadline
				}

				if c.expectedDeadline.IsZero() {
					require.True(t, workspaceBuild.Deadline.IsZero())
				} else {
					require.WithinDuration(t, c.expectedDeadline, workspaceBuild.Deadline, 15*time.Second, "deadline does not match expected")
				}
				if c.expectedMaxDeadline.IsZero() {
					require.True(t, workspaceBuild.MaxDeadline.IsZero())
				} else {
					require.WithinDuration(t, c.expectedMaxDeadline, workspaceBuild.MaxDeadline, 15*time.Second, "max deadline does not match expected")
					require.GreaterOrEqual(t, workspaceBuild.MaxDeadline.Unix(), workspaceBuild.Deadline.Unix(), "max deadline is smaller than deadline")
				}

				require.Len(t, auditor.AuditLogs(), 1)
				var additionalFields audit.AdditionalFields
				err = json.Unmarshal(auditor.AuditLogs()[0].AdditionalFields, &additionalFields)
				require.NoError(t, err)
				require.Equal(t, workspace.ID, additionalFields.WorkspaceID)
			})
		}
	})
	t.Run("WorkspaceBuild_CrossWorkspaceAppRebindRejected", func(t *testing.T) {
		t.Parallel()

		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		srv, db, _, pd := setup(t, false, &overrides{provisionerdLogger: &logger})

		// Given: a victim workspace whose agent owns an app with a known UUID.
		victimAppID, victimAgentID, victimSlug := setupWorkspaceAppRebindVictim(
			t, db, pd.OrganizationID,
		)

		// Given: an attacker workspace with a running build job acquired by the
		// provisioner daemon.
		attackerUser := dbgen.User(t, db, database.User{})
		attackerTemplate := dbgen.Template(t, db, database.Template{
			CreatedBy:      attackerUser.ID,
			OrganizationID: pd.OrganizationID,
		})
		attackerVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      attackerUser.ID,
			OrganizationID: pd.OrganizationID,
			TemplateID:     uuid.NullUUID{UUID: attackerTemplate.ID, Valid: true},
			JobID:          uuid.New(),
		})
		attackerWorkspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			TemplateID:     attackerTemplate.ID,
			OwnerID:        attackerUser.ID,
			OrganizationID: pd.OrganizationID,
		})
		attackerBuildID := uuid.New()
		attackerJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			InitiatorID: attackerUser.ID,
			Type:        database.ProvisionerJobTypeWorkspaceBuild,
			Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
				WorkspaceBuildID: attackerBuildID,
			})),
			OrganizationID: pd.OrganizationID,
		})
		dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			ID:                attackerBuildID,
			JobID:             attackerJob.ID,
			WorkspaceID:       attackerWorkspace.ID,
			TemplateVersionID: attackerVersion.ID,
			InitiatorID:       attackerUser.ID,
			Transition:        database.WorkspaceTransitionStart,
			Reason:            database.BuildReasonInitiator,
		})
		_, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID:  pd.OrganizationID,
			WorkerID:        uuid.NullUUID{UUID: pd.ID, Valid: true},
			Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
			StartedAt:       sql.NullTime{Time: time.Now(), Valid: true},
			ProvisionerTags: must(json.Marshal(attackerJob.Tags)),
		})
		require.NoError(t, err)

		// When: the attacker's build completes with an app that reuses the
		// victim's app UUID but points at the attacker's (new) agent.
		attackerAgent := &sdkproto.Agent{
			Id:   uuid.NewString(),
			Name: "dev",
			Auth: &sdkproto.Agent_Token{Token: uuid.NewString()},
			Apps: []*sdkproto.App{{
				Id:   victimAppID.String(),
				Slug: "attacker-app",
			}},
		}
		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: attackerJob.ID.String(),
			Type: &proto.CompletedJob_WorkspaceBuild_{
				WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
					State: []byte{},
					Resources: []*sdkproto.Resource{{
						Name:   "example",
						Type:   "aws_instance",
						Agents: []*sdkproto.Agent{attackerAgent},
					}},
				},
			},
		})
		// Then: the build is rejected with the cross-tenant rebind error.
		require.Error(t, err)
		require.ErrorContains(t, err, "already bound to a workspace-owned agent")
		assertWorkspaceAppRebindWarning(
			t,
			logSink,
			workspaceAppRebindWarning{
				jobID:   attackerJob.ID,
				appID:   victimAppID,
				slug:    "attacker-app",
				agentID: attackerAgent.Id,
			},
		)

		// And: the victim's app remains bound to the victim agent, unchanged.
		victimApps, err := db.GetWorkspaceAppsByAgentID(ctx, victimAgentID)
		require.NoError(t, err)
		require.Len(t, victimApps, 1)
		require.Equal(t, victimAppID, victimApps[0].ID)
		require.Equal(t, victimAgentID, victimApps[0].AgentID)
		require.Equal(t, victimSlug, victimApps[0].Slug)
	})
	t.Run("TemplateDryRun", func(t *testing.T) {
		t.Parallel()
		srv, db, _, pd := setup(t, false, &overrides{})
		user := dbgen.User(t, db, database.User{})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          uuid.New(),
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:            version.JobID,
			Provisioner:   database.ProvisionerTypeEcho,
			Type:          database.ProvisionerJobTypeTemplateVersionDryRun,
			StorageMethod: database.ProvisionerStorageMethodFile,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
				TemplateVersionID: version.ID,
			})),
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			WorkerID: uuid.NullUUID{
				UUID:  pd.ID,
				Valid: true,
			},
			Types:    []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes: database.DefaultProvisionerDaemonJobTypes(),
			StartedAt: sql.NullTime{
				Time:  dbtime.Now(),
				Valid: true,
			},
			OrganizationID:  pd.OrganizationID,
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)

		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: job.ID.String(),
			Type: &proto.CompletedJob_TemplateDryRun_{
				TemplateDryRun: &proto.CompletedJob_TemplateDryRun{
					Resources: []*sdkproto.Resource{{
						Name: "something",
						Type: "aws_instance",
					}},
				},
			},
		})
		require.NoError(t, err)
	})

	t.Run("TemplateDryRun_CrossWorkspaceAppRebindRejected", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		srv, db, _, pd := setup(t, false, &overrides{provisionerdLogger: &logger})

		victimAppID, victimAgentID, victimSlug := setupWorkspaceAppRebindVictim(
			t, db, pd.OrganizationID,
		)

		user := dbgen.User(t, db, database.User{})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          uuid.New(),
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:            version.JobID,
			Provisioner:   database.ProvisionerTypeEcho,
			Type:          database.ProvisionerJobTypeTemplateVersionDryRun,
			StorageMethod: database.ProvisionerStorageMethodFile,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
				TemplateVersionID: version.ID,
			})),
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			WorkerID:        uuid.NullUUID{UUID: pd.ID, Valid: true},
			Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
			StartedAt:       sql.NullTime{Time: dbtime.Now(), Valid: true},
			OrganizationID:  pd.OrganizationID,
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)

		dryRunAgent := &sdkproto.Agent{
			Name: "dev",
			Auth: &sdkproto.Agent_Token{Token: uuid.NewString()},
			Apps: []*sdkproto.App{{
				Id:   victimAppID.String(),
				Slug: "dry-run-app",
			}},
		}
		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: job.ID.String(),
			Type: &proto.CompletedJob_TemplateDryRun_{
				TemplateDryRun: &proto.CompletedJob_TemplateDryRun{
					Resources: []*sdkproto.Resource{{
						Name:   "something",
						Type:   "aws_instance",
						Agents: []*sdkproto.Agent{dryRunAgent},
					}},
				},
			},
		})
		require.Error(t, err)
		require.ErrorContains(t, err, "already bound to a workspace-owned agent")
		assertWorkspaceAppRebindWarning(
			t,
			logSink,
			workspaceAppRebindWarning{
				jobID: job.ID,
				appID: victimAppID,
				slug:  "dry-run-app",
			},
		)

		victimApps, err := db.GetWorkspaceAppsByAgentID(ctx, victimAgentID)
		require.NoError(t, err)
		require.Len(t, victimApps, 1)
		require.Equal(t, victimAppID, victimApps[0].ID)
		require.Equal(t, victimAgentID, victimApps[0].AgentID)
		require.Equal(t, victimSlug, victimApps[0].Slug)
	})

	t.Run("TemplateImport_CrossWorkspaceAppRebindRejected", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		srv, db, _, pd := setup(t, false, &overrides{provisionerdLogger: &logger})

		victimAppID, victimAgentID, victimSlug := setupWorkspaceAppRebindVictim(
			t, db, pd.OrganizationID,
		)

		user := dbgen.User(t, db, database.User{})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			JobID:          uuid.New(),
		})
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:            version.JobID,
			Provisioner:   database.ProvisionerTypeEcho,
			Type:          database.ProvisionerJobTypeTemplateVersionImport,
			StorageMethod: database.ProvisionerStorageMethodFile,
			Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
				TemplateVersionID: version.ID,
			})),
			OrganizationID: pd.OrganizationID,
			Tags:           pd.Tags,
		})
		require.NoError(t, err)
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			WorkerID:        uuid.NullUUID{UUID: pd.ID, Valid: true},
			Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
			StartedAt:       sql.NullTime{Time: dbtime.Now(), Valid: true},
			OrganizationID:  pd.OrganizationID,
			ProvisionerTags: must(json.Marshal(job.Tags)),
		})
		require.NoError(t, err)

		importAgent := &sdkproto.Agent{
			Name: "dev",
			Auth: &sdkproto.Agent_Token{Token: uuid.NewString()},
			Apps: []*sdkproto.App{{
				Id:   victimAppID.String(),
				Slug: "import-app",
			}},
		}
		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: job.ID.String(),
			Type: &proto.CompletedJob_TemplateImport_{
				TemplateImport: &proto.CompletedJob_TemplateImport{
					StartResources: []*sdkproto.Resource{{
						Name:   "something",
						Type:   "aws_instance",
						Agents: []*sdkproto.Agent{importAgent},
					}},
					Plan: []byte("{}"),
				},
			},
		})
		require.Error(t, err)
		require.ErrorContains(t, err, "already bound to a workspace-owned agent")
		assertWorkspaceAppRebindWarning(
			t,
			logSink,
			workspaceAppRebindWarning{
				jobID: job.ID,
				appID: victimAppID,
				slug:  "import-app",
			},
		)

		victimApps, err := db.GetWorkspaceAppsByAgentID(ctx, victimAgentID)
		require.NoError(t, err)
		require.Len(t, victimApps, 1)
		require.Equal(t, victimAppID, victimApps[0].ID)
		require.Equal(t, victimAgentID, victimApps[0].AgentID)
		require.Equal(t, victimSlug, victimApps[0].Slug)
	})

	t.Run("Modules", func(t *testing.T) {
		t.Parallel()

		templateVersionID := uuid.New()
		workspaceBuildID := uuid.New()

		cases := []struct {
			name                 string
			job                  *proto.CompletedJob
			expectedResources    []database.WorkspaceResource
			expectedModules      []database.WorkspaceModule
			provisionerJobParams database.InsertProvisionerJobParams
		}{
			{
				name: "TemplateDryRun",
				job: &proto.CompletedJob{
					Type: &proto.CompletedJob_TemplateDryRun_{
						TemplateDryRun: &proto.CompletedJob_TemplateDryRun{
							Resources: []*sdkproto.Resource{{
								Name:       "something",
								Type:       "aws_instance",
								ModulePath: "module.test1",
							}, {
								Name:       "something2",
								Type:       "aws_instance",
								ModulePath: "",
							}},
							Modules: []*sdkproto.Module{
								{
									Key:     "test1",
									Version: "1.0.0",
									Source:  "github.com/example/example",
								},
							},
						},
					},
				},
				expectedResources: []database.WorkspaceResource{{
					Name: "something",
					Type: "aws_instance",
					ModulePath: sql.NullString{
						String: "module.test1",
						Valid:  true,
					},
					Transition: database.WorkspaceTransitionStart,
				}, {
					Name: "something2",
					Type: "aws_instance",
					ModulePath: sql.NullString{
						String: "",
						Valid:  true,
					},
					Transition: database.WorkspaceTransitionStart,
				}},
				expectedModules: []database.WorkspaceModule{{
					Key:        "test1",
					Version:    "1.0.0",
					Source:     "github.com/example/example",
					Transition: database.WorkspaceTransitionStart,
				}},
				provisionerJobParams: database.InsertProvisionerJobParams{
					Type: database.ProvisionerJobTypeTemplateVersionDryRun,
					Input: must(json.Marshal(provisionerdserver.TemplateVersionDryRunJob{
						TemplateVersionID: templateVersionID,
					})),
				},
			},
			{
				name: "TemplateImport",
				job: &proto.CompletedJob{
					Type: &proto.CompletedJob_TemplateImport_{
						TemplateImport: &proto.CompletedJob_TemplateImport{
							StartResources: []*sdkproto.Resource{{
								Name:       "something",
								Type:       "aws_instance",
								ModulePath: "module.test1",
							}},
							StartModules: []*sdkproto.Module{
								{
									Key:     "test1",
									Version: "1.0.0",
									Source:  "github.com/example/example",
								},
								{
									Key:     "test2",
									Version: "2.0.0",
									Source:  "github.com/example2/example",
								},
							},
							StopResources: []*sdkproto.Resource{{
								Name:       "something2",
								Type:       "aws_instance",
								ModulePath: "module.test2",
							}},
							Plan: []byte("{}"),
						},
					},
				},
				provisionerJobParams: database.InsertProvisionerJobParams{
					Type: database.ProvisionerJobTypeTemplateVersionImport,
					Input: must(json.Marshal(provisionerdserver.TemplateVersionImportJob{
						TemplateVersionID: templateVersionID,
					})),
				},
				expectedResources: []database.WorkspaceResource{{
					Name: "something",
					Type: "aws_instance",
					ModulePath: sql.NullString{
						String: "module.test1",
						Valid:  true,
					},
					Transition: database.WorkspaceTransitionStart,
				}, {
					Name: "something2",
					Type: "aws_instance",
					ModulePath: sql.NullString{
						String: "module.test2",
						Valid:  true,
					},
					Transition: database.WorkspaceTransitionStop,
				}},
				expectedModules: []database.WorkspaceModule{{
					Key:        "test1",
					Version:    "1.0.0",
					Source:     "github.com/example/example",
					Transition: database.WorkspaceTransitionStart,
				}, {
					Key:        "test2",
					Version:    "2.0.0",
					Source:     "github.com/example2/example",
					Transition: database.WorkspaceTransitionStart,
				}},
			},
			{
				name: "WorkspaceBuild",
				job: &proto.CompletedJob{
					Type: &proto.CompletedJob_WorkspaceBuild_{
						WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
							Resources: []*sdkproto.Resource{{
								Name:       "something",
								Type:       "aws_instance",
								ModulePath: "module.test1",
							}, {
								Name:       "something2",
								Type:       "aws_instance",
								ModulePath: "",
							}},
							Modules: []*sdkproto.Module{
								{
									Key:     "test1",
									Version: "1.0.0",
									Source:  "github.com/example/example",
								},
							},
						},
					},
				},
				expectedResources: []database.WorkspaceResource{{
					Name: "something",
					Type: "aws_instance",
					ModulePath: sql.NullString{
						String: "module.test1",
						Valid:  true,
					},
					Transition: database.WorkspaceTransitionStart,
				}, {
					Name: "something2",
					Type: "aws_instance",
					ModulePath: sql.NullString{
						String: "",
						Valid:  true,
					},
					Transition: database.WorkspaceTransitionStart,
				}},
				expectedModules: []database.WorkspaceModule{{
					Key:        "test1",
					Version:    "1.0.0",
					Source:     "github.com/example/example",
					Transition: database.WorkspaceTransitionStart,
				}},
				provisionerJobParams: database.InsertProvisionerJobParams{
					Type: database.ProvisionerJobTypeWorkspaceBuild,
					Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
						WorkspaceBuildID: workspaceBuildID,
					})),
				},
			},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				srv, db, _, pd := setup(t, false, &overrides{})
				jobParams := c.provisionerJobParams
				if jobParams.ID == uuid.Nil {
					jobParams.ID = uuid.New()
				}
				if jobParams.Provisioner == "" {
					jobParams.Provisioner = database.ProvisionerTypeEcho
				}
				if jobParams.StorageMethod == "" {
					jobParams.StorageMethod = database.ProvisionerStorageMethodFile
				}
				if jobParams.Tags == nil {
					jobParams.Tags = pd.Tags
				}
				if jobParams.OrganizationID == uuid.Nil {
					jobParams.OrganizationID = pd.OrganizationID
				}
				user := dbgen.User(t, db, database.User{})
				job, err := db.InsertProvisionerJob(ctx, jobParams)
				require.NoError(t, err)

				tpl := dbgen.Template(t, db, database.Template{
					CreatedBy:      user.ID,
					OrganizationID: pd.OrganizationID,
				})
				tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
					ID:             templateVersionID,
					CreatedBy:      user.ID,
					OrganizationID: pd.OrganizationID,
					TemplateID:     uuid.NullUUID{UUID: tpl.ID, Valid: true},
					JobID:          job.ID,
				})

				if jobParams.Type == database.ProvisionerJobTypeWorkspaceBuild {
					workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
						TemplateID:     tpl.ID,
						OrganizationID: pd.OrganizationID,
						OwnerID:        user.ID,
					})
					_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
						ID:                workspaceBuildID,
						JobID:             job.ID,
						WorkspaceID:       workspace.ID,
						TemplateVersionID: tv.ID,
					})
				}

				require.NoError(t, err)
				_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
					WorkerID: uuid.NullUUID{
						UUID:  pd.ID,
						Valid: true,
					},
					OrganizationID:  pd.OrganizationID,
					Types:           []database.ProvisionerType{jobParams.Provisioner},
					JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
					ProvisionerTags: must(json.Marshal(job.Tags)),
					StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
				})
				require.NoError(t, err)

				completedJob := c.job
				completedJob.JobId = job.ID.String()

				_, err = srv.CompleteJob(ctx, completedJob)
				require.NoError(t, err)

				resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
				require.NoError(t, err)
				require.Len(t, resources, len(c.expectedResources))

				for _, expectedResource := range c.expectedResources {
					for i, resource := range resources {
						if resource.Name == expectedResource.Name &&
							resource.Type == expectedResource.Type &&
							resource.ModulePath == expectedResource.ModulePath &&
							resource.Transition == expectedResource.Transition {
							resources[i] = database.WorkspaceResource{Name: "matched"}
						}
					}
				}
				// all resources should be matched
				for _, resource := range resources {
					require.Equal(t, "matched", resource.Name)
				}

				modules, err := db.GetWorkspaceModulesByJobID(ctx, job.ID)
				require.NoError(t, err)
				require.Len(t, modules, len(c.expectedModules))

				for _, expectedModule := range c.expectedModules {
					for i, module := range modules {
						if module.Key == expectedModule.Key &&
							module.Version == expectedModule.Version &&
							module.Source == expectedModule.Source &&
							module.Transition == expectedModule.Transition {
							modules[i] = database.WorkspaceModule{Key: "matched"}
						}
					}
				}
				for _, module := range modules {
					require.Equal(t, "matched", module.Key)
				}
			})
		}
	})

	t.Run("ReinitializePrebuiltAgents", func(t *testing.T) {
		t.Parallel()
		type testcase struct {
			name                    string
			shouldReinitializeAgent bool
		}

		for _, tc := range []testcase{
			// Whether or not there are presets and those presets define prebuilds, etc
			// are all irrelevant at this level. Those factors are useful earlier in the process.
			// Everything relevant to this test is determined by the value of `PrebuildClaimedByUser`
			// on the provisioner job. As such, there are only two significant test cases:
			{
				name:                    "claimed prebuild",
				shouldReinitializeAgent: true,
			},
			{
				name:                    "not a claimed prebuild",
				shouldReinitializeAgent: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				// GIVEN an enqueued provisioner job and its dependencies:

				srv, db, ps, pd := setup(t, false, &overrides{})

				buildID := uuid.New()
				jobInput := provisionerdserver.WorkspaceProvisionJob{
					WorkspaceBuildID: buildID,
				}
				if tc.shouldReinitializeAgent { // This is the key lever in the test
					// GIVEN the enqueued provisioner job is for a workspace being claimed by a user:
					jobInput.PrebuiltWorkspaceBuildStage = sdkproto.PrebuiltWorkspaceBuildStage_CLAIM
				}
				input, err := json.Marshal(jobInput)
				require.NoError(t, err)

				ctx := testutil.Context(t, testutil.WaitShort)
				job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
					ID:             uuid.New(),
					CreatedAt:      dbtime.Now(),
					UpdatedAt:      dbtime.Now(),
					OrganizationID: pd.OrganizationID,
					InitiatorID:    uuid.New(),
					Input:          input,
					Provisioner:    database.ProvisionerTypeEcho,
					StorageMethod:  database.ProvisionerStorageMethodFile,
					Type:           database.ProvisionerJobTypeWorkspaceBuild,
					Tags:           pd.Tags,
				})
				require.NoError(t, err)

				user := dbgen.User(t, db, database.User{})
				tpl := dbgen.Template(t, db, database.Template{
					OrganizationID: pd.OrganizationID,
					CreatedBy:      user.ID,
				})
				tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
					OrganizationID: pd.OrganizationID,
					TemplateID:     uuid.NullUUID{UUID: tpl.ID, Valid: true},
					JobID:          job.ID,
					CreatedBy:      user.ID,
				})
				workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
					TemplateID:     tpl.ID,
					OrganizationID: pd.OrganizationID,
					OwnerID:        user.ID,
				})
				_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
					ID:                buildID,
					JobID:             job.ID,
					WorkspaceID:       workspace.ID,
					TemplateVersionID: tv.ID,
				})
				_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
					OrganizationID: pd.OrganizationID,
					WorkerID: uuid.NullUUID{
						UUID:  pd.ID,
						Valid: true,
					},
					Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
					JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
					ProvisionerTags: must(json.Marshal(job.Tags)),
					StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
				})
				require.NoError(t, err)

				// GIVEN something is listening to process workspace reinitialization:
				reinitChan, cancel, err := agplprebuilds.NewPubsubWorkspaceClaimListener(ps, testutil.Logger(t)).ListenForWorkspaceClaims(ctx, workspace.ID)
				require.NoError(t, err)
				defer cancel()

				// WHEN the job is completed
				completedJob := proto.CompletedJob{
					JobId: job.ID.String(),
					Type: &proto.CompletedJob_WorkspaceBuild_{
						WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{},
					},
				}
				_, err = srv.CompleteJob(ctx, &completedJob)
				require.NoError(t, err)

				if tc.shouldReinitializeAgent {
					event := testutil.RequireReceive(ctx, t, reinitChan)
					require.Equal(t, workspace.ID, event.WorkspaceID)
				} else {
					select {
					case <-reinitChan:
						t.Fatal("unexpected reinitialization event published")
					default:
						// OK
					}
				}
			})
		}
	})

	t.Run("WorkspaceBuildRejectsBadScriptDependency", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		srv, db, ps, pd := setup(t, false, &overrides{})

		user := dbgen.User(t, db, database.User{})
		template := dbgen.Template(t, db, database.Template{
			CreatedBy:      user.ID,
			Name:           "template",
			Provisioner:    database.ProvisionerTypeEcho,
			OrganizationID: pd.OrganizationID,
		})
		file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
		workspaceTable := dbgen.Workspace(t, db, database.WorkspaceTable{
			TemplateID:     template.ID,
			OwnerID:        user.ID,
			OrganizationID: pd.OrganizationID,
		})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			TemplateID: uuid.NullUUID{
				UUID:  template.ID,
				Valid: true,
			},
			JobID: uuid.New(),
		})
		buildID := uuid.New()
		job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
			FileID:      file.ID,
			InitiatorID: user.ID,
			Type:        database.ProvisionerJobTypeWorkspaceBuild,
			Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
				WorkspaceBuildID: buildID,
			})),
			OrganizationID: pd.OrganizationID,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			ID:                buildID,
			JobID:             job.ID,
			WorkspaceID:       workspaceTable.ID,
			InitiatorID:       user.ID,
			TemplateVersionID: version.ID,
			Transition:        database.WorkspaceTransitionStart,
			Reason:            database.BuildReasonInitiator,
		})
		_, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID: pd.OrganizationID,
			WorkerID: uuid.NullUUID{
				UUID:  pd.ID,
				Valid: true,
			},
			Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
			ProvisionerTags: must(json.Marshal(job.Tags)),
			StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
		})
		require.NoError(t, err)

		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: job.ID.String(),
			Type: &proto.CompletedJob_WorkspaceBuild_{
				WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
					State: []byte{},
					Resources: []*sdkproto.Resource{
						{
							Name: "vm-ok",
							Type: "aws_instance",
							Agents: []*sdkproto.Agent{{
								Name: "main",
								Auth: &sdkproto.Agent_Token{Token: uuid.NewString()},
								Scripts: []*sdkproto.Script{
									{DisplayName: "Clone repo", ResourceAddress: "coder_script.clone_repo"},
								},
							}},
						},
						{
							Name: "vm-bad",
							Type: "aws_instance",
							Agents: []*sdkproto.Agent{{
								Name: "other",
								Auth: &sdkproto.Agent_Token{Token: uuid.NewString()},
								Scripts: []*sdkproto.Script{
									{
										DisplayName:     "Install tools",
										ResourceAddress: "coder_script.install_tools",
										Dependencies: []*sdkproto.ScriptDependency{{
											PrerequisiteResourceAddress: "coder_script.clone_repo",
											// Requirement is left at UNSPECIFIED on purpose.
										}},
									},
								},
							}},
						},
					},
				},
			},
		})
		require.ErrorContains(t, err, `script "coder_script.install_tools" dependencies: dependency 0: unsupported requirement`)

		// The first resource was valid, but the whole job rolls back.
		resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
		require.NoError(t, err)
		require.Empty(t, resources, "the transaction must roll back every row of the job")
	})

	t.Run("PrebuiltWorkspaceClaimWithResourceReplacements", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)

		// Given: a mock prebuild orchestrator which stores calls to TrackResourceReplacement.
		done := make(chan struct{})
		orchestrator := &mockPrebuildsOrchestrator{
			ReconciliationOrchestrator: agplprebuilds.DefaultReconciler,
			done:                       done,
		}
		srv, db, ps, pd := setup(t, false, &overrides{
			prebuildsOrchestrator: orchestrator,
		})

		// Given: a workspace build which simulates claiming a prebuild.
		user := dbgen.User(t, db, database.User{})
		template := dbgen.Template(t, db, database.Template{
			CreatedBy:      user.ID,
			Name:           "template",
			Provisioner:    database.ProvisionerTypeEcho,
			OrganizationID: pd.OrganizationID,
		})
		file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
		workspaceTable := dbgen.Workspace(t, db, database.WorkspaceTable{
			TemplateID:     template.ID,
			OwnerID:        user.ID,
			OrganizationID: pd.OrganizationID,
		})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID,
			TemplateID: uuid.NullUUID{
				UUID:  template.ID,
				Valid: true,
			},
			JobID: uuid.New(),
		})
		buildID := uuid.New()
		job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
			FileID:      file.ID,
			InitiatorID: user.ID,
			Type:        database.ProvisionerJobTypeWorkspaceBuild,
			Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
				WorkspaceBuildID:            buildID,
				PrebuiltWorkspaceBuildStage: sdkproto.PrebuiltWorkspaceBuildStage_CLAIM,
			})),
			OrganizationID: pd.OrganizationID,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			ID:                buildID,
			JobID:             job.ID,
			WorkspaceID:       workspaceTable.ID,
			InitiatorID:       user.ID,
			TemplateVersionID: version.ID,
			Transition:        database.WorkspaceTransitionStart,
			Reason:            database.BuildReasonInitiator,
		})
		_, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID: pd.OrganizationID,
			WorkerID: uuid.NullUUID{
				UUID:  pd.ID,
				Valid: true,
			},
			Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
			ProvisionerTags: must(json.Marshal(job.Tags)),
			StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
		})
		require.NoError(t, err)

		// When: a replacement is encountered.
		replacements := []*sdkproto.ResourceReplacement{
			{
				Resource: "docker_container[0]",
				Paths:    []string{"env"},
			},
		}

		// Then: CompleteJob makes a call to TrackResourceReplacement.
		_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: job.ID.String(),
			Type: &proto.CompletedJob_WorkspaceBuild_{
				WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
					State:                []byte{},
					ResourceReplacements: replacements,
				},
			},
		})
		require.NoError(t, err)

		// Then: the replacements are as we expected.
		testutil.RequireReceive(ctx, t, done)
		require.Equal(t, replacements, orchestrator.replacements)
	})
}

func setupWorkspaceAppRebindVictim(
	t *testing.T,
	db database.Store,
	organizationID uuid.UUID,
) (appID uuid.UUID, agentID uuid.UUID, slug string) {
	t.Helper()

	victimUser := dbgen.User(t, db, database.User{})
	victimTemplate := dbgen.Template(t, db, database.Template{
		CreatedBy:      victimUser.ID,
		OrganizationID: organizationID,
	})
	victimVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		CreatedBy:      victimUser.ID,
		OrganizationID: organizationID,
		TemplateID:     uuid.NullUUID{UUID: victimTemplate.ID, Valid: true},
	})
	victimWorkspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		TemplateID:     victimTemplate.ID,
		OwnerID:        victimUser.ID,
		OrganizationID: organizationID,
	})
	victimJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		OrganizationID: organizationID,
		StartedAt:      sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true},
		CompletedAt:    sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true},
	})
	dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		JobID:             victimJob.ID,
		WorkspaceID:       victimWorkspace.ID,
		TemplateVersionID: victimVersion.ID,
		InitiatorID:       victimUser.ID,
		Transition:        database.WorkspaceTransitionStart,
		Reason:            database.BuildReasonInitiator,
	})
	victimResource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		JobID: victimJob.ID,
	})
	victimAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
		ResourceID: victimResource.ID,
	})
	victimAppID := uuid.New()
	const victimSlug = "code-server"
	dbgen.WorkspaceApp(t, db, database.WorkspaceApp{
		ID:      victimAppID,
		AgentID: victimAgent.ID,
		Slug:    victimSlug,
	})

	return victimAppID, victimAgent.ID, victimSlug
}

type mockPrebuildsOrchestrator struct {
	agplprebuilds.ReconciliationOrchestrator

	replacements []*sdkproto.ResourceReplacement
	done         chan struct{}
}

func (m *mockPrebuildsOrchestrator) TrackResourceReplacement(_ context.Context, _, _ uuid.UUID, replacements []*sdkproto.ResourceReplacement) {
	m.replacements = replacements
	m.done <- struct{}{}
}

func TestInsertWorkspacePresetsAndParameters(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name         string
		givenPresets []*sdkproto.Preset
	}

	testCases := []testCase{
		{
			name: "no presets",
		},
		{
			name: "one preset with no parameters",
			givenPresets: []*sdkproto.Preset{
				{
					Name: "preset1",
				},
			},
		},
		{
			name: "one preset, no parameters, requesting prebuilds",
			givenPresets: []*sdkproto.Preset{
				{
					Name: "preset1",
					Prebuild: &sdkproto.Prebuild{
						Instances: 1,
					},
				},
			},
		},
		{
			name: "one preset with multiple parameters, requesting 0 prebuilds",
			givenPresets: []*sdkproto.Preset{
				{
					Name: "preset1",
					Parameters: []*sdkproto.PresetParameter{
						{
							Name:  "param1",
							Value: "value1",
						},
					},
					Prebuild: &sdkproto.Prebuild{
						Instances: 0,
					},
				},
			},
		},
		{
			name: "one preset with multiple parameters",
			givenPresets: []*sdkproto.Preset{
				{
					Name: "preset1",
					Parameters: []*sdkproto.PresetParameter{
						{
							Name:  "param1",
							Value: "value1",
						},
						{
							Name:  "param2",
							Value: "value2",
						},
					},
				},
			},
		},
		{
			name: "one preset, multiple parameters, requesting prebuilds",
			givenPresets: []*sdkproto.Preset{
				{
					Name: "preset1",
					Parameters: []*sdkproto.PresetParameter{
						{
							Name:  "param1",
							Value: "value1",
						},
						{
							Name:  "param2",
							Value: "value2",
						},
					},
					Prebuild: &sdkproto.Prebuild{
						Instances: 1,
					},
				},
			},
		},
		{
			name: "multiple presets with parameters",
			givenPresets: []*sdkproto.Preset{
				{
					Name: "preset1",
					Parameters: []*sdkproto.PresetParameter{
						{
							Name:  "param1",
							Value: "value1",
						},
						{
							Name:  "param2",
							Value: "value2",
						},
					},
					Prebuild: &sdkproto.Prebuild{
						Instances: 1,
					},
				},
				{
					Name: "preset2",
					Parameters: []*sdkproto.PresetParameter{
						{
							Name:  "param3",
							Value: "value3",
						},
						{
							Name:  "param4",
							Value: "value4",
						},
					},
				},
			},
		},
	}

	for _, c := range testCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			logger := testutil.Logger(t)
			db, ps := dbtestutil.NewDB(t)
			org := dbgen.Organization(t, db, database.Organization{})
			user := dbgen.User(t, db, database.User{})

			job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
				Type:           database.ProvisionerJobTypeWorkspaceBuild,
				OrganizationID: org.ID,
			})
			templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
				JobID:          job.ID,
				OrganizationID: org.ID,
				CreatedBy:      user.ID,
			})

			err := provisionerdserver.InsertWorkspacePresetsAndParameters(
				ctx,
				logger,
				db,
				job.ID,
				templateVersion.ID,
				c.givenPresets,
				time.Now(),
			)
			require.NoError(t, err)

			gotPresets, err := db.GetPresetsByTemplateVersionID(ctx, templateVersion.ID)
			require.NoError(t, err)
			require.Len(t, gotPresets, len(c.givenPresets))

			for _, givenPreset := range c.givenPresets {
				var foundPreset *database.TemplateVersionPreset
				for _, gotPreset := range gotPresets {
					if givenPreset.Name == gotPreset.Name {
						foundPreset = &gotPreset
						break
					}
				}
				require.NotNil(t, foundPreset, "preset %s not found in parameters", givenPreset.Name)

				gotPresetParameters, err := db.GetPresetParametersByPresetID(ctx, foundPreset.ID)
				require.NoError(t, err)
				require.Len(t, gotPresetParameters, len(givenPreset.Parameters))

				for _, givenParameter := range givenPreset.Parameters {
					foundMatch := false
					for _, gotParameter := range gotPresetParameters {
						nameMatches := givenParameter.Name == gotParameter.Name
						valueMatches := givenParameter.Value == gotParameter.Value
						if nameMatches && valueMatches {
							foundMatch = true
							break
						}
					}
					require.True(t, foundMatch, "preset parameter %s not found in parameters", givenParameter.Name)
				}
				if givenPreset.Prebuild == nil {
					require.False(t, foundPreset.DesiredInstances.Valid)
				}
				if givenPreset.Prebuild != nil {
					require.True(t, foundPreset.DesiredInstances.Valid)
					require.Equal(t, givenPreset.Prebuild.Instances, foundPreset.DesiredInstances.Int32)
				}
			}
		})
	}

	t.Run("duplicate preset names", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		logger := testutil.Logger(t)
		db, ps := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		user := dbgen.User(t, db, database.User{})
		job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			OrganizationID: org.ID,
		})
		templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			JobID:          job.ID,
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})

		err := provisionerdserver.InsertWorkspacePresetsAndParameters(
			ctx,
			logger,
			db,
			job.ID,
			templateVersion.ID,
			[]*sdkproto.Preset{{Name: "daily-driver"}, {Name: "daily-driver"}},
			time.Now(),
		)
		require.ErrorContains(t, err, `duplicate preset name, must be unique per template: "daily-driver"`)
	})
}

func TestInsertWorkspaceResource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	insert := func(db database.Store, jobID uuid.UUID, resource *sdkproto.Resource) error {
		return provisionerdserver.InsertWorkspaceResource(ctx, db, jobID, database.WorkspaceTransitionStart, resource, &telemetry.Snapshot{})
	}
	insertWithProtoIDs := func(db database.Store, jobID uuid.UUID, resource *sdkproto.Resource) error {
		return provisionerdserver.InsertWorkspaceResource(ctx, db, jobID, database.WorkspaceTransitionStart, resource, &telemetry.Snapshot{}, provisionerdserver.InsertWorkspaceResourceWithAgentIDsFromProto())
	}
	t.Run("NoAgents", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
		})
		require.NoError(t, err)
		resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
		require.NoError(t, err)
		require.Len(t, resources, 1)
	})
	t.Run("InvalidAgentToken", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				Auth: &sdkproto.Agent_Token{
					Token: "bananas",
				},
			}},
		})
		require.ErrorContains(t, err, "invalid UUID length")
	})
	t.Run("DuplicateApps", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				Apps: []*sdkproto.App{{
					Slug: "a",
				}, {
					Slug: "a",
				}},
			}},
		})
		require.ErrorContains(t, err, `duplicate app slug, must be unique per template: "a"`)

		db, _ = dbtestutil.NewDB(t)
		job = dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err = insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev1",
				Apps: []*sdkproto.App{{
					Slug: "a",
				}},
			}, {
				Name: "dev2",
				Apps: []*sdkproto.App{{
					Slug: "a",
				}},
			}},
		})
		require.ErrorContains(t, err, `duplicate app slug, must be unique per template: "a"`)
	})
	t.Run("AppSlugInvalid", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				Apps: []*sdkproto.App{{
					Slug: "dev_1",
				}},
			}},
		})
		require.ErrorContains(t, err, `app slug "dev_1" does not match regex`)
		err = insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				Apps: []*sdkproto.App{{
					Slug: "dev--1",
				}},
			}},
		})
		require.ErrorContains(t, err, `app slug "dev--1" does not match regex`)
		err = insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				Apps: []*sdkproto.App{{
					Slug: "Dev",
				}},
			}},
		})
		require.ErrorContains(t, err, `app slug "Dev" does not match regex`)
	})
	t.Run("ExternalAppURLInvalid", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				Apps: []*sdkproto.App{{
					Slug:     "evil",
					External: true,
					Url:      "javascript://x/%0aalert(1)",
				}},
			}},
		})
		require.ErrorContains(t, err, `invalid external url "javascript://x/%0aalert(1)" for app "evil"`)
	})
	t.Run("DuplicateAgentNames", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		// case-insensitive-unique
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
			}, {
				Name: "Dev",
			}},
		})
		require.ErrorContains(t, err, "duplicate agent name")
		err = insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
			}, {
				Name: "dev",
			}},
		})
		require.ErrorContains(t, err, "duplicate agent name")
	})
	t.Run("AgentNameInvalid", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "Dev",
			}},
		})
		require.NoError(t, err) // uppercase is still allowed
		err = insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev_1",
			}},
		})
		require.ErrorContains(t, err, `agent name "dev_1" contains underscores`) // custom error for underscores
		err = insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev--1",
			}},
		})
		require.ErrorContains(t, err, `agent name "dev--1" does not match regex`)
	})
	t.Run("Success", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name:      "something",
			Type:      "aws_instance",
			DailyCost: 10,
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				Env: map[string]string{
					"something": "test",
				},
				OperatingSystem: "linux",
				Architecture:    "amd64",
				Auth: &sdkproto.Agent_Token{
					Token: uuid.NewString(),
				},
				Apps: []*sdkproto.App{{
					Slug: "a",
				}},
				ExtraEnvs: []*sdkproto.Env{
					{
						Name:  "something", // Duplicate, already set by Env.
						Value: "I should be discarded!",
					},
					{
						Name:  "else",
						Value: "I laugh in the face of danger.",
					},
				},
				Scripts: []*sdkproto.Script{
					{
						// A legacy inline startup_script has no Terraform
						// address of its own.
						DisplayName: "Startup",
						Icon:        "/test.png",
					},
					{
						DisplayName:     "Clone repo",
						ResourceAddress: "coder_script.clone_repo",
					},
					{
						DisplayName:     "Install tools",
						ResourceAddress: "coder_script.install_tools",
						Dependencies: []*sdkproto.ScriptDependency{{
							PrerequisiteResourceAddress: "coder_script.clone_repo",
							Requirement:                 sdkproto.ScriptDependencyRequirement_SCRIPT_DEPENDENCY_REQUIREMENT_SUCCESS,
						}},
					},
				},
				DisplayApps: &sdkproto.DisplayApps{
					Vscode:               true,
					PortForwardingHelper: true,
					SshHelper:            true,
				},
			}},
		})
		require.NoError(t, err)
		resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
		require.NoError(t, err)
		require.Len(t, resources, 1)
		require.EqualValues(t, 10, resources[0].DailyCost)
		agents, err := db.GetWorkspaceAgentsByResourceIDs(ctx, []uuid.UUID{resources[0].ID})
		require.NoError(t, err)
		require.Len(t, agents, 1)
		agent := agents[0]
		require.Equal(t, uuid.NullUUID{}, agent.ParentID)
		require.Equal(t, "amd64", agent.Architecture)
		require.Equal(t, "linux", agent.OperatingSystem)
		want, err := json.Marshal(map[string]string{
			"something": "test",
			"else":      "I laugh in the face of danger.",
		})
		require.NoError(t, err)
		got, err := json.Marshal(agent.EnvironmentVariables.RawMessage)
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.ElementsMatch(t, []database.DisplayApp{
			database.DisplayAppPortForwardingHelper,
			database.DisplayAppSSHHelper,
			database.DisplayAppVscode,
		}, agent.DisplayApps)

		scripts, err := db.GetWorkspaceAgentScriptsByAgentIDs(ctx, []uuid.UUID{agent.ID})
		require.NoError(t, err)
		require.Len(t, scripts, 3)
		byName := make(map[string]database.GetWorkspaceAgentScriptsByAgentIDsRow, len(scripts))
		for _, script := range scripts {
			byName[script.DisplayName] = script
		}
		require.Equal(t, "", byName["Startup"].ResourceAddress)
		require.JSONEq(t, `[]`, string(byName["Startup"].Dependencies))
		require.Equal(t, "coder_script.clone_repo", byName["Clone repo"].ResourceAddress)
		require.JSONEq(t, `[]`, string(byName["Clone repo"].Dependencies))
		require.Equal(t, "coder_script.install_tools", byName["Install tools"].ResourceAddress)
		require.JSONEq(t,
			`[{"prerequisite_resource_address":"coder_script.clone_repo","requirement":"success"}]`,
			string(byName["Install tools"].Dependencies),
		)
	})

	t.Run("RejectsBadDependency", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				Scripts: []*sdkproto.Script{
					{DisplayName: "Clone repo", ResourceAddress: "coder_script.clone_repo"},
					{
						DisplayName:     "Install tools",
						ResourceAddress: "coder_script.install_tools",
						Dependencies: []*sdkproto.ScriptDependency{{
							PrerequisiteResourceAddress: "coder_script.clone_repo",
							// Requirement is left at UNSPECIFIED on purpose.
						}},
					},
				},
			}},
		})
		require.ErrorContains(t, err, `script "coder_script.install_tools" dependencies: dependency 0: unsupported requirement`)
	})

	t.Run("AllDisplayApps", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name: "dev",
				DisplayApps: &sdkproto.DisplayApps{
					Vscode:               true,
					VscodeInsiders:       true,
					SshHelper:            true,
					PortForwardingHelper: true,
					WebTerminal:          true,
				},
			}},
		})
		require.NoError(t, err)
		resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
		require.NoError(t, err)
		require.Len(t, resources, 1)
		agents, err := db.GetWorkspaceAgentsByResourceIDs(ctx, []uuid.UUID{resources[0].ID})
		require.NoError(t, err)
		require.Len(t, agents, 1)
		agent := agents[0]
		require.ElementsMatch(t, database.AllDisplayAppValues(), agent.DisplayApps)
	})

	t.Run("DisableDefaultApps", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name:        "dev",
				DisplayApps: &sdkproto.DisplayApps{},
			}},
		})
		require.NoError(t, err)
		resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
		require.NoError(t, err)
		require.Len(t, resources, 1)
		agents, err := db.GetWorkspaceAgentsByResourceIDs(ctx, []uuid.UUID{resources[0].ID})
		require.NoError(t, err)
		require.Len(t, agents, 1)
		agent := agents[0]
		// An empty array (as opposed to nil) should be returned to indicate
		// that all apps are disabled.
		require.Equal(t, []database.DisplayApp{}, agent.DisplayApps)
	})

	t.Run("ResourcesMonitoring", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})
		err := insert(db, job.ID, &sdkproto.Resource{
			Name: "something",
			Type: "aws_instance",
			Agents: []*sdkproto.Agent{{
				Name:        "dev",
				DisplayApps: &sdkproto.DisplayApps{},
				ResourcesMonitoring: &sdkproto.ResourcesMonitoring{
					Memory: &sdkproto.MemoryResourceMonitor{
						Enabled:   true,
						Threshold: 80,
					},
					Volumes: []*sdkproto.VolumeResourceMonitor{
						{
							Path:      "/volume1",
							Enabled:   true,
							Threshold: 90,
						},
						{
							Path:      "/volume2",
							Enabled:   true,
							Threshold: 50,
						},
					},
				},
			}},
		})
		require.NoError(t, err)
		resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
		require.NoError(t, err)
		require.Len(t, resources, 1)
		agents, err := db.GetWorkspaceAgentsByResourceIDs(ctx, []uuid.UUID{resources[0].ID})
		require.NoError(t, err)
		require.Len(t, agents, 1)

		agent := agents[0]
		memMonitor, err := db.FetchMemoryResourceMonitorsByAgentID(ctx, agent.ID)
		require.NoError(t, err)
		volMonitors, err := db.FetchVolumesResourceMonitorsByAgentID(ctx, agent.ID)
		require.NoError(t, err)

		require.Equal(t, int32(80), memMonitor.Threshold)
		require.Len(t, volMonitors, 2)
		require.Equal(t, int32(90), volMonitors[0].Threshold)
		require.Equal(t, "/volume1", volMonitors[0].Path)
		require.Equal(t, int32(50), volMonitors[1].Threshold)
		require.Equal(t, "/volume2", volMonitors[1].Path)
	})

	t.Run("Devcontainers", func(t *testing.T) {
		t.Parallel()

		agentID := uuid.New()
		subAgentID := uuid.New()
		devcontainerID := uuid.New()
		devcontainerID2 := uuid.New()

		tests := []struct {
			name                string
			resource            *sdkproto.Resource
			wantErr             string
			protoIDsOnly        bool // when true, only run with insertWithProtoIDs (e.g., for UUID parsing error tests)
			expectSubAgentCount int
			check               func(t *testing.T, db database.Store, parentAgent database.WorkspaceAgent, subAgents []database.WorkspaceAgent, useProtoIDs bool)
		}{
			{
				name: "OK",
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{
							{Id: devcontainerID.String(), Name: "foo", WorkspaceFolder: "/workspace1"},
							{Id: devcontainerID2.String(), Name: "bar", WorkspaceFolder: "/workspace2", ConfigPath: "/workspace2/.devcontainer/devcontainer.json"},
						},
					}},
				},
				expectSubAgentCount: 0,
				check: func(t *testing.T, db database.Store, parentAgent database.WorkspaceAgent, _ []database.WorkspaceAgent, useProtoIDs bool) {
					require.Equal(t, "dev", parentAgent.Name)

					devcontainers, err := db.GetWorkspaceAgentDevcontainersByAgentID(ctx, parentAgent.ID)
					require.NoError(t, err)
					sort.Slice(devcontainers, func(i, j int) bool {
						return devcontainers[i].Name > devcontainers[j].Name
					})
					require.Len(t, devcontainers, 2)
					if useProtoIDs {
						assert.Equal(t, devcontainerID, devcontainers[0].ID)
						assert.Equal(t, devcontainerID2, devcontainers[1].ID)
					} else {
						assert.NotEqual(t, uuid.Nil, devcontainers[0].ID)
						assert.NotEqual(t, uuid.Nil, devcontainers[1].ID)
					}
					assert.Equal(t, "foo", devcontainers[0].Name)
					assert.Equal(t, "/workspace1", devcontainers[0].WorkspaceFolder)
					assert.Equal(t, "", devcontainers[0].ConfigPath)
					assert.False(t, devcontainers[0].SubagentID.Valid)
					assert.Equal(t, "bar", devcontainers[1].Name)
					assert.Equal(t, "/workspace2", devcontainers[1].WorkspaceFolder)
					assert.Equal(t, "/workspace2/.devcontainer/devcontainer.json", devcontainers[1].ConfigPath)
					assert.False(t, devcontainers[1].SubagentID.Valid)
				},
			},
			{
				name: "SubAgentWithAllResources",
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:              agentID.String(),
						Name:            "dev",
						Architecture:    "amd64",
						OperatingSystem: "linux",
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "full-subagent",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							Apps: []*sdkproto.App{
								{Slug: "code-server", DisplayName: "VS Code", Url: "http://localhost:8080"},
							},
							Scripts: []*sdkproto.Script{
								{DisplayName: "Startup", Script: "echo start", RunOnStart: true},
							},
							Envs: []*sdkproto.Env{
								{Name: "EDITOR", Value: "vim"},
							},
						}},
					}},
				},
				expectSubAgentCount: 1,
				check: func(t *testing.T, db database.Store, parentAgent database.WorkspaceAgent, subAgents []database.WorkspaceAgent, useProtoIDs bool) {
					require.Len(t, subAgents, 1)
					subAgent := subAgents[0]
					if useProtoIDs {
						require.Equal(t, subAgentID, subAgent.ID)
					} else {
						require.NotEqual(t, uuid.Nil, subAgent.ID)
					}

					assert.Equal(t, parentAgent.ID, subAgent.ParentID.UUID)
					assert.Equal(t, parentAgent.Architecture, subAgent.Architecture)
					assert.Equal(t, parentAgent.OperatingSystem, subAgent.OperatingSystem)

					apps, err := db.GetWorkspaceAppsByAgentID(ctx, subAgent.ID)
					require.NoError(t, err)
					require.Len(t, apps, 1)
					assert.Equal(t, "code-server", apps[0].Slug)

					scripts, err := db.GetWorkspaceAgentScriptsByAgentIDs(ctx, []uuid.UUID{subAgent.ID})
					require.NoError(t, err)
					require.Len(t, scripts, 1)
					assert.Equal(t, "Startup", scripts[0].DisplayName)

					var envVars map[string]string
					err = json.Unmarshal(subAgent.EnvironmentVariables.RawMessage, &envVars)
					require.NoError(t, err)
					assert.Equal(t, "vim", envVars["EDITOR"])

					devcontainers, err := db.GetWorkspaceAgentDevcontainersByAgentID(ctx, parentAgent.ID)
					require.NoError(t, err)
					require.Len(t, devcontainers, 1)
					assert.True(t, devcontainers[0].SubagentID.Valid)
					if useProtoIDs {
						assert.Equal(t, subAgentID, devcontainers[0].SubagentID.UUID)
					} else {
						assert.Equal(t, subAgent.ID, devcontainers[0].SubagentID.UUID)
					}
				},
			},
			{
				name: "SubAgentWithOrderedScripts",
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "repo",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							Scripts: []*sdkproto.Script{
								{DisplayName: "a", ResourceAddress: "coder_script.a", RunOnStart: true},
								{
									DisplayName:     "b",
									ResourceAddress: "coder_script.b",
									RunOnStart:      true,
									Dependencies: []*sdkproto.ScriptDependency{{
										PrerequisiteResourceAddress: "coder_script.a",
										Requirement:                 sdkproto.ScriptDependencyRequirement_SCRIPT_DEPENDENCY_REQUIREMENT_COMPLETION,
									}},
								},
							},
						}},
					}},
				},
				expectSubAgentCount: 1,
				check: func(t *testing.T, db database.Store, parentAgent database.WorkspaceAgent, subAgents []database.WorkspaceAgent, _ bool) {
					require.Len(t, subAgents, 1)

					// The devcontainer's own scripts live under the subagent.
					scripts, err := db.GetWorkspaceAgentScriptsByAgentIDs(ctx, []uuid.UUID{subAgents[0].ID})
					require.NoError(t, err)
					require.Len(t, scripts, 2)
					byName := make(map[string]database.GetWorkspaceAgentScriptsByAgentIDsRow, len(scripts))
					for _, script := range scripts {
						byName[script.DisplayName] = script
					}
					assert.Equal(t, "coder_script.a", byName["a"].ResourceAddress)
					assert.JSONEq(t, `[]`, string(byName["a"].Dependencies))
					assert.Equal(t, "coder_script.b", byName["b"].ResourceAddress)
					assert.JSONEq(t,
						`[{"prerequisite_resource_address":"coder_script.a","requirement":"completion"}]`,
						string(byName["b"].Dependencies),
					)

					// The start script coderd adds to the parent has no
					// address and nothing can order it.
					parentScripts, err := db.GetWorkspaceAgentScriptsByAgentIDs(ctx, []uuid.UUID{parentAgent.ID})
					require.NoError(t, err)
					require.Len(t, parentScripts, 1)
					assert.Equal(t, "Dev Container (repo)", parentScripts[0].DisplayName)
					assert.Equal(t, "", parentScripts[0].ResourceAddress)
					assert.JSONEq(t, `[]`, string(parentScripts[0].Dependencies))
				},
			},
			{
				name:    "SubAgentRejectsBadDependency",
				wantErr: `script "coder_script.b" dependencies: dependency 0: unsupported requirement`,
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "repo",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							Scripts: []*sdkproto.Script{{
								DisplayName:     "b",
								ResourceAddress: "coder_script.b",
								Dependencies: []*sdkproto.ScriptDependency{{
									PrerequisiteResourceAddress: "coder_script.a",
								}},
							}},
						}},
					}},
				},
			},
			{
				name: "MultipleDevcontainersWithSubagents",
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{
							{
								Id:              devcontainerID.String(),
								Name:            "frontend",
								WorkspaceFolder: "/workspace/frontend",
								SubagentId:      subAgentID.String(),
								Apps: []*sdkproto.App{
									{Slug: "frontend-app", DisplayName: "Frontend"},
								},
							},
							{
								Id:              devcontainerID2.String(),
								Name:            "backend",
								WorkspaceFolder: "/workspace/backend",
								SubagentId:      uuid.New().String(),
								Apps: []*sdkproto.App{
									{Slug: "backend-app", DisplayName: "Backend"},
								},
							},
						},
					}},
				},
				expectSubAgentCount: 2,
				check: func(t *testing.T, db database.Store, parentAgent database.WorkspaceAgent, subAgents []database.WorkspaceAgent, _ bool) {
					for _, subAgent := range subAgents {
						apps, err := db.GetWorkspaceAppsByAgentID(ctx, subAgent.ID)
						require.NoError(t, err)
						require.Len(t, apps, 1, "each subagent should have exactly one app")
					}

					devcontainers, err := db.GetWorkspaceAgentDevcontainersByAgentID(ctx, parentAgent.ID)
					require.NoError(t, err)
					require.Len(t, devcontainers, 2)
					for _, dc := range devcontainers {
						assert.True(t, dc.SubagentID.Valid, "devcontainer %s should have subagent", dc.Name)
					}
				},
			},
			{
				name:    "SubAgentDuplicateAppSlugs",
				wantErr: `duplicate app slug, must be unique per template: "my-app"`,
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "with-dup-apps",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							Apps: []*sdkproto.App{
								{Slug: "my-app", DisplayName: "App 1"},
								{Slug: "my-app", DisplayName: "App 2"},
							},
						}},
					}},
				},
			},
			{
				name:    "SubAgentInvalidAppSlug",
				wantErr: `app slug "Invalid_Slug" does not match regex`,
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "with-invalid-app",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							Apps: []*sdkproto.App{
								{Slug: "Invalid_Slug", DisplayName: "Bad App"},
							},
						}},
					}},
				},
			},
			{
				name:    "SubAgentAppSlugConflictsWithParentAgent",
				wantErr: `duplicate app slug, must be unique per template: "shared-app"`,
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Apps: []*sdkproto.App{
							{Slug: "shared-app", DisplayName: "Parent App"},
						},
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "dc",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							Apps: []*sdkproto.App{
								{Slug: "shared-app", DisplayName: "Child App"},
							},
						}},
					}},
				},
			},
			{
				name:    "SubAgentAppSlugConflictsBetweenSubagents",
				wantErr: `duplicate app slug, must be unique per template: "conflicting-app"`,
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{
							{
								Id:              devcontainerID.String(),
								Name:            "dc1",
								WorkspaceFolder: "/workspace1",
								SubagentId:      subAgentID.String(),
								Apps: []*sdkproto.App{
									{Slug: "conflicting-app", DisplayName: "App in DC1"},
								},
							},
							{
								Id:              devcontainerID2.String(),
								Name:            "dc2",
								WorkspaceFolder: "/workspace2",
								SubagentId:      uuid.New().String(),
								Apps: []*sdkproto.App{
									{Slug: "conflicting-app", DisplayName: "App in DC2"},
								},
							},
						},
					}},
				},
			},
			{
				name:         "SubAgentInvalidSubagentID",
				wantErr:      "parse subagent id",
				protoIDsOnly: true, // UUID parsing errors only occur with proto IDs
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "invalid-subagent",
							WorkspaceFolder: "/workspace",
							SubagentId:      "not-a-valid-uuid",
							Apps:            []*sdkproto.App{{Slug: "app", DisplayName: "App"}},
						}},
					}},
				},
			},
			{
				name:         "SubAgentInvalidAppID",
				wantErr:      "parse app uuid",
				protoIDsOnly: true, // UUID parsing errors only occur with proto IDs
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "with-invalid-app-id",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							Apps:            []*sdkproto.App{{Id: "not-a-uuid", Slug: "my-app", DisplayName: "App"}},
						}},
					}},
				},
			},
			{
				// This test verifies that subagents created via
				// devcontainers do not inherit the parent agent's
				// AuthInstanceID.
				// Context: https://github.com/coder/coder/pull/22196
				name: "SubAgentDoesNotInheritAuthInstanceID",
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:              agentID.String(),
						Name:            "dev",
						Architecture:    "amd64",
						OperatingSystem: "linux",
						Auth: &sdkproto.Agent_InstanceId{
							InstanceId: "parent-instance-id",
						},
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "sub",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							Apps: []*sdkproto.App{
								{Slug: "code-server", DisplayName: "VS Code", Url: "http://localhost:8080"},
							},
						}},
					}},
				},
				expectSubAgentCount: 1,
				check: func(t *testing.T, db database.Store, parentAgent database.WorkspaceAgent, subAgents []database.WorkspaceAgent, _ bool) {
					// Parent should have the AuthInstanceID set.
					require.True(t, parentAgent.AuthInstanceID.Valid, "parent agent should have an AuthInstanceID")
					require.Equal(t, "parent-instance-id", parentAgent.AuthInstanceID.String)

					require.Len(t, subAgents, 1)
					subAgent := subAgents[0]

					// Sub-agent must NOT inherit the parent's AuthInstanceID.
					assert.False(t, subAgent.AuthInstanceID.Valid, "sub-agent should not have an AuthInstanceID")
					assert.Empty(t, subAgent.AuthInstanceID.String, "sub-agent AuthInstanceID string should be empty")

					// Looking up by the parent's instance ID must still
					// return the parent, not the sub-agent.
					agents, err := db.GetWorkspaceAgentsByInstanceID(ctx, parentAgent.AuthInstanceID.String)
					require.NoError(t, err)
					require.Len(t, agents, 1)
					lookedUp := agents[0]
					assert.Equal(t, parentAgent.ID, lookedUp.ID, "instance ID lookup should still return the parent agent")
				},
			},
			{
				// This test verifies the backward-compatibility behavior where a
				// devcontainer with a SubagentId but no apps, scripts, or envs does
				// NOT create a subagent.
				name: "SubAgentBackwardCompatNoResources",
				resource: &sdkproto.Resource{
					Name: "something",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Id:   agentID.String(),
						Name: "dev",
						Devcontainers: []*sdkproto.Devcontainer{{
							Id:              devcontainerID.String(),
							Name:            "no-resources",
							WorkspaceFolder: "/workspace",
							SubagentId:      subAgentID.String(),
							// Intentionally no Apps, Scripts, or Envs.
						}},
					}},
				},
				expectSubAgentCount: 0,
				check: func(t *testing.T, db database.Store, parentAgent database.WorkspaceAgent, _ []database.WorkspaceAgent, _ bool) {
					devcontainers, err := db.GetWorkspaceAgentDevcontainersByAgentID(ctx, parentAgent.ID)
					require.NoError(t, err)
					require.Len(t, devcontainers, 1)
					assert.Equal(t, "no-resources", devcontainers[0].Name)
					assert.False(t, devcontainers[0].SubagentID.Valid,
						"devcontainer with SubagentId but no apps/scripts/envs should not have a subagent (backward compatibility)")
				},
			},
		}

		for _, tt := range tests {
			for _, useProtoIDs := range []bool{false, true} {
				if tt.protoIDsOnly && !useProtoIDs {
					continue
				}

				name := tt.name
				if useProtoIDs {
					name += "/WithProtoIDs"
				} else {
					name += "/WithoutProtoIDs"
				}

				t.Run(name, func(t *testing.T) {
					t.Parallel()

					db, _ := dbtestutil.NewDB(t)
					job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})

					var err error
					if useProtoIDs {
						err = insertWithProtoIDs(db, job.ID, tt.resource)
					} else {
						err = insert(db, job.ID, tt.resource)
					}

					if tt.wantErr != "" {
						require.ErrorContains(t, err, tt.wantErr)
						return
					}
					require.NoError(t, err)

					resources, err := db.GetWorkspaceResourcesByJobID(ctx, job.ID)
					require.NoError(t, err)
					require.Len(t, resources, 1)

					agents, err := db.GetWorkspaceAgentsByResourceIDs(ctx, []uuid.UUID{resources[0].ID})
					require.NoError(t, err)

					var parentAgent database.WorkspaceAgent
					var subAgents []database.WorkspaceAgent
					for _, agent := range agents {
						if agent.ParentID.Valid {
							subAgents = append(subAgents, agent)
						} else {
							parentAgent = agent
						}
					}
					require.NotEqual(t, uuid.Nil, parentAgent.ID)
					require.Len(t, subAgents, tt.expectSubAgentCount, "expected %d subagents", tt.expectSubAgentCount)

					tt.check(t, db, parentAgent, subAgents, useProtoIDs)
				})
			}
		}
	})
}

func TestNotifications(t *testing.T) {
	t.Parallel()

	t.Run("Workspace deletion", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name               string
			deletionReason     database.BuildReason
			shouldNotify       bool
			shouldSelfInitiate bool
		}{
			{
				name:           "initiated by autodelete",
				deletionReason: database.BuildReasonAutodelete,
				shouldNotify:   true,
			},
			{
				name:               "initiated by self",
				deletionReason:     database.BuildReasonInitiator,
				shouldNotify:       false,
				shouldSelfInitiate: true,
			},
			{
				name:               "initiated by someone else",
				deletionReason:     database.BuildReasonInitiator,
				shouldNotify:       true,
				shouldSelfInitiate: false,
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := context.Background()
				notifEnq := &notificationstest.FakeEnqueuer{}

				srv, db, ps, pd := setup(t, false, &overrides{
					notificationEnqueuer: notifEnq,
				})

				user := dbgen.User(t, db, database.User{})
				initiator := user
				if !tc.shouldSelfInitiate {
					initiator = dbgen.User(t, db, database.User{})
				}

				template := dbgen.Template(t, db, database.Template{
					CreatedBy:      user.ID,
					Name:           "template",
					Provisioner:    database.ProvisionerTypeEcho,
					OrganizationID: pd.OrganizationID,
				})
				template, err := db.GetTemplateByID(ctx, template.ID)
				require.NoError(t, err)
				file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
				workspaceTable := dbgen.Workspace(t, db, database.WorkspaceTable{
					TemplateID:     template.ID,
					OwnerID:        user.ID,
					OrganizationID: pd.OrganizationID,
				})
				version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
					CreatedBy:      user.ID,
					OrganizationID: pd.OrganizationID,
					TemplateID: uuid.NullUUID{
						UUID:  template.ID,
						Valid: true,
					},
					JobID: uuid.New(),
				})
				wsBuildID := uuid.New()
				job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
					FileID:      file.ID,
					InitiatorID: initiator.ID,
					Type:        database.ProvisionerJobTypeWorkspaceBuild,
					Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
						WorkspaceBuildID: wsBuildID,
					})),
					OrganizationID: pd.OrganizationID,
					CreatedAt:      time.Now(),
					UpdatedAt:      time.Now(),
				})
				_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
					ID:                wsBuildID,
					JobID:             job.ID,
					WorkspaceID:       workspaceTable.ID,
					TemplateVersionID: version.ID,
					InitiatorID:       initiator.ID,
					Transition:        database.WorkspaceTransitionDelete,
					Reason:            tc.deletionReason,
				})
				_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
					OrganizationID: pd.OrganizationID,
					WorkerID: uuid.NullUUID{
						UUID:  pd.ID,
						Valid: true,
					},
					Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
					JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
					ProvisionerTags: must(json.Marshal(job.Tags)),
					StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
				})
				require.NoError(t, err)

				_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
					JobId: job.ID.String(),
					Type: &proto.CompletedJob_WorkspaceBuild_{
						WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
							State: []byte{},
							Resources: []*sdkproto.Resource{{
								Name: "example",
								Type: "aws_instance",
							}},
						},
					},
				})
				require.NoError(t, err)

				workspace, err := db.GetWorkspaceByID(ctx, workspaceTable.ID)
				require.NoError(t, err)
				require.True(t, workspace.Deleted)

				if tc.shouldNotify {
					// Validate that the notification was sent and contained the expected values.
					sent := notifEnq.Sent()
					require.Len(t, sent, 1)
					require.Equal(t, sent[0].UserID, user.ID)
					require.Contains(t, sent[0].Targets, template.ID)
					require.Contains(t, sent[0].Targets, workspace.ID)
					require.Contains(t, sent[0].Targets, workspace.OrganizationID)
					require.Contains(t, sent[0].Targets, user.ID)
					if tc.deletionReason == database.BuildReasonInitiator {
						require.Equal(t, initiator.Username, sent[0].Labels["initiator"])
					}
				} else {
					require.Len(t, notifEnq.Sent(), 0)
				}
			})
		}
	})

	t.Run("Workspace build failed", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string

			buildReason  database.BuildReason
			shouldNotify bool
		}{
			{
				name:         "initiated by owner",
				buildReason:  database.BuildReasonInitiator,
				shouldNotify: false,
			},
			{
				name:         "initiated by autostart",
				buildReason:  database.BuildReasonAutostart,
				shouldNotify: true,
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := context.Background()
				notifEnq := &notificationstest.FakeEnqueuer{}

				//	Otherwise `(*Server).FailJob` fails with:
				// audit log - get build {"error": "sql: no rows in result set"}
				ignoreLogErrors := true
				srv, db, ps, pd := setup(t, ignoreLogErrors, &overrides{
					notificationEnqueuer: notifEnq,
				})

				user := dbgen.User(t, db, database.User{})
				initiator := user

				template := dbgen.Template(t, db, database.Template{
					CreatedBy:      user.ID,
					Name:           "template",
					Provisioner:    database.ProvisionerTypeEcho,
					OrganizationID: pd.OrganizationID,
				})
				file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
				workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
					TemplateID:     template.ID,
					OwnerID:        user.ID,
					OrganizationID: pd.OrganizationID,
				})
				version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
					CreatedBy:      user.ID,
					OrganizationID: pd.OrganizationID,
					TemplateID: uuid.NullUUID{
						UUID:  template.ID,
						Valid: true,
					},
					JobID: uuid.New(),
				})
				wsBuildID := uuid.New()
				job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
					ID:          uuid.New(),
					FileID:      file.ID,
					InitiatorID: initiator.ID,
					Type:        database.ProvisionerJobTypeWorkspaceBuild,
					Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
						WorkspaceBuildID: wsBuildID,
					})),
					OrganizationID: pd.OrganizationID,
					CreatedAt:      time.Now(),
					UpdatedAt:      time.Now(),
				})
				_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
					ID:                wsBuildID,
					JobID:             job.ID,
					WorkspaceID:       workspace.ID,
					TemplateVersionID: version.ID,
					InitiatorID:       initiator.ID,
					Transition:        database.WorkspaceTransitionDelete,
					Reason:            tc.buildReason,
				})
				_, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
					OrganizationID: pd.OrganizationID,
					WorkerID: uuid.NullUUID{
						UUID:  pd.ID,
						Valid: true,
					},
					Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
					JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
					ProvisionerTags: must(json.Marshal(job.Tags)),
					StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
				})
				require.NoError(t, err)

				_, err = srv.FailJob(ctx, &proto.FailedJob{
					JobId: job.ID.String(),
					Type: &proto.FailedJob_WorkspaceBuild_{
						WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{
							State: []byte{},
						},
					},
				})
				require.NoError(t, err)

				if tc.shouldNotify {
					// Validate that the notification was sent and contained the expected values.
					sent := notifEnq.Sent()
					require.Len(t, sent, 1)
					require.Equal(t, sent[0].UserID, user.ID)
					require.Contains(t, sent[0].Targets, template.ID)
					require.Contains(t, sent[0].Targets, workspace.ID)
					require.Contains(t, sent[0].Targets, workspace.OrganizationID)
					require.Contains(t, sent[0].Targets, user.ID)
					require.Equal(t, string(tc.buildReason), sent[0].Labels["reason"])
				} else {
					require.Len(t, notifEnq.Sent(), 0)
				}
			})
		}
	})

	t.Run("Manual build failed, template admins notified", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()

		// given
		notifEnq := &notificationstest.FakeEnqueuer{}
		srv, db, ps, pd := setup(t, true /* ignoreLogErrors */, &overrides{notificationEnqueuer: notifEnq})

		templateAdmin := dbgen.User(t, db, database.User{RBACRoles: []string{codersdk.RoleTemplateAdmin}})
		_ /* other template admin, should not receive notification */ = dbgen.User(t, db, database.User{RBACRoles: []string{codersdk.RoleTemplateAdmin}})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: templateAdmin.ID, OrganizationID: pd.OrganizationID})
		user := dbgen.User(t, db, database.User{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: pd.OrganizationID})

		template := dbgen.Template(t, db, database.Template{
			CreatedBy: user.ID,
			Name:      "template", DisplayName: "William's Template", Provisioner: database.ProvisionerTypeEcho, OrganizationID: pd.OrganizationID,
		})
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			TemplateID: template.ID, OwnerID: user.ID, OrganizationID: pd.OrganizationID,
		})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			CreatedBy:      user.ID,
			OrganizationID: pd.OrganizationID, TemplateID: uuid.NullUUID{UUID: template.ID, Valid: true}, JobID: uuid.New(),
		})
		wsBuildID := uuid.New()
		job := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
			FileID:         dbgen.File(t, db, database.File{CreatedBy: user.ID}).ID,
			InitiatorID:    user.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			Input:          must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{WorkspaceBuildID: wsBuildID})),
			OrganizationID: pd.OrganizationID,
		})
		build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			ID:          wsBuildID,
			JobID:       job.ID,
			WorkspaceID: workspace.ID, TemplateVersionID: version.ID, InitiatorID: user.ID, Transition: database.WorkspaceTransitionDelete, Reason: database.BuildReasonInitiator,
		})
		_, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID:  pd.OrganizationID,
			WorkerID:        uuid.NullUUID{UUID: pd.ID, Valid: true},
			Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
			ProvisionerTags: must(json.Marshal(job.Tags)),
			StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
		})
		require.NoError(t, err)

		// when
		_, err = srv.FailJob(ctx, &proto.FailedJob{
			JobId: job.ID.String(), Type: &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{State: []byte{}}},
		})
		require.NoError(t, err)

		// then
		sent := notifEnq.Sent()
		require.Len(t, sent, 1)
		assert.Equal(t, sent[0].UserID, templateAdmin.ID)
		assert.Equal(t, sent[0].TemplateID, notifications.TemplateWorkspaceManualBuildFailed)
		assert.Contains(t, sent[0].Targets, template.ID)
		assert.Contains(t, sent[0].Targets, workspace.ID)
		assert.Contains(t, sent[0].Targets, workspace.OrganizationID)
		assert.Contains(t, sent[0].Targets, user.ID)
		assert.Equal(t, workspace.Name, sent[0].Labels["name"])
		assert.Equal(t, template.DisplayName, sent[0].Labels["template_name"])
		assert.Equal(t, version.Name, sent[0].Labels["template_version_name"])
		assert.Equal(t, user.Username, sent[0].Labels["initiator"])
		assert.Equal(t, user.Username, sent[0].Labels["workspace_owner_username"])
		assert.Equal(t, strconv.Itoa(int(build.BuildNumber)), sent[0].Labels["workspace_build_number"])
	})
}

func TestServer_ExpirePrebuildsSessionToken(t *testing.T) {
	t.Parallel()

	// Given: a prebuilt workspace where an API key was previously created for the prebuilds user.
	var (
		ctx             = testutil.Context(t, testutil.WaitShort)
		srv, db, ps, pd = setup(t, false, nil)
		user            = dbgen.User(t, db, database.User{})
		template        = dbgen.Template(t, db, database.Template{
			OrganizationID: pd.OrganizationID,
			CreatedBy:      user.ID,
		})
		version = dbgen.TemplateVersion(t, db, database.TemplateVersion{
			TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
			OrganizationID: pd.OrganizationID,
			CreatedBy:      user.ID,
		})
		workspace = dbgen.Workspace(t, db, database.WorkspaceTable{
			OrganizationID: pd.OrganizationID,
			TemplateID:     template.ID,
			OwnerID:        database.PrebuildsSystemUserID,
		})
		workspaceBuildID = uuid.New()
		buildJob         = dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
			OrganizationID: pd.OrganizationID,
			FileID:         dbgen.File(t, db, database.File{CreatedBy: user.ID}).ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
				WorkspaceBuildID: workspaceBuildID,
			})),
			InitiatorID: database.PrebuildsSystemUserID,
			Tags:        pd.Tags,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			ID:                workspaceBuildID,
			WorkspaceID:       workspace.ID,
			TemplateVersionID: version.ID,
			JobID:             buildJob.ID,
			Transition:        database.WorkspaceTransitionStart,
			InitiatorID:       database.PrebuildsSystemUserID,
		})
		existingKey, _ = dbgen.APIKey(t, db, database.APIKey{
			UserID:    database.PrebuildsSystemUserID,
			TokenName: provisionerdserver.WorkspaceSessionTokenName(database.PrebuildsSystemUserID, workspace.ID),
		})
	)

	// When: the prebuild claim job is acquired
	fs := newFakeStream(ctx)
	err := srv.AcquireJobWithCancel(fs)
	require.NoError(t, err)
	job, err := fs.waitForJob()
	require.NoError(t, err)
	require.NotNil(t, job)
	require.NotNil(t, job.Type, "acquired job type was nil?!")
	workspaceBuildJob := job.Type.(*proto.AcquiredJob_WorkspaceBuild_).WorkspaceBuild
	require.NotNil(t, workspaceBuildJob.Metadata)

	// Assert test invariant: we acquired the expected build job
	require.Equal(t, workspaceBuildID.String(), workspaceBuildJob.WorkspaceBuildId)
	// Then: The session token should be deleted
	_, err = db.GetAPIKeyByID(ctx, existingKey.ID)
	require.ErrorIs(t, err, sql.ErrNoRows, "api key for prebuilds user should be deleted")
}

type workspaceAppRebindWarning struct {
	jobID   uuid.UUID
	appID   uuid.UUID
	slug    string
	agentID string
}

func assertWorkspaceAppRebindWarning(t *testing.T, logSink *recordingSlogSink, want workspaceAppRebindWarning) {
	t.Helper()

	for _, entry := range logSink.Entries() {
		if entry.Message != "workspace app rebind rejected by SQL guard" {
			continue
		}

		require.Equal(t, slog.LevelWarn, entry.Level)
		require.Contains(t, entry.File, "coderd/provisionerdserver/provisionerdserver.go")
		require.NotContains(t, entry.Func, "warnWorkspaceAppRebindRejected")
		fields := slogFieldsByName(entry.Fields)
		require.Equal(t, want.jobID.String(), fields["job_id"])
		require.Equal(t, want.appID.String(), fields["app_id"])
		require.Equal(t, want.slug, fields["app_slug"])
		agentID, ok := fields["agent_id"].(string)
		require.True(t, ok)
		require.NotEqual(t, uuid.Nil.String(), agentID)
		if want.agentID != "" {
			require.Equal(t, want.agentID, agentID)
		} else {
			_, err := uuid.Parse(agentID)
			require.NoError(t, err)
		}
		return
	}

	require.Fail(t, "expected workspace app rebind warning")
}

type recordingSlogSink struct {
	mu      sync.Mutex
	entries []slog.SinkEntry
}

func (s *recordingSlogSink) LogEntry(_ context.Context, entry slog.SinkEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, entry)
}

func (*recordingSlogSink) Sync() {}

func (s *recordingSlogSink) Entries() []slog.SinkEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]slog.SinkEntry(nil), s.entries...)
}

func slogFieldsByName(fields []slog.Field) map[string]any {
	byName := make(map[string]any, len(fields))
	for _, field := range fields {
		byName[field.Name] = field.Value
	}
	return byName
}

type overrides struct {
	ctx                         context.Context
	deploymentValues            *codersdk.DeploymentValues
	externalAuthConfigs         []*externalauth.Config
	templateScheduleStore       *atomic.Pointer[schedule.TemplateScheduleStore]
	userQuietHoursScheduleStore *atomic.Pointer[schedule.UserQuietHoursScheduleStore]
	usageInserter               *atomic.Pointer[usage.Inserter]
	clock                       *quartz.Mock
	acquireJobLongPollDuration  time.Duration
	heartbeatFn                 func(ctx context.Context) error
	heartbeatInterval           time.Duration
	auditor                     audit.Auditor
	notificationEnqueuer        notifications.Enqueuer
	prebuildsOrchestrator       agplprebuilds.ReconciliationOrchestrator
	provisionerdLogger          *slog.Logger
	keyID                       uuid.UUID
	sessionCancel               context.CancelFunc
	// jobTypes are the job types the daemon declares. It defaults to
	// database.DefaultProvisionerDaemonJobTypes.
	jobTypes []database.ProvisionerJobType
	// wrapStore wraps the store that the server reads and writes through,
	// below its authorization.
	wrapStore func(database.Store) database.Store
	// accessURL is the server's access URL. It defaults to an empty URL.
	accessURL *url.URL
	// apiVersion is the daemon's provisionerd API version. It defaults to
	// proto.CurrentVersion.
	apiVersion string
}

func setup(t *testing.T, ignoreLogErrors bool, ov *overrides) (proto.DRPCProvisionerDaemonServer, database.Store, pubsub.Pubsub, database.ProvisionerDaemon) {
	t.Helper()
	logger := testutil.Logger(t)
	db, ps := dbtestutil.NewDB(t)
	defOrg, err := db.GetDefaultOrganization(context.Background())
	require.NoError(t, err, "default org not found")

	deploymentValues := coderdtest.DeploymentValues(t)
	var externalAuthConfigs []*externalauth.Config
	tss := testTemplateScheduleStore()
	uqhss := testUserQuietHoursScheduleStore()
	usageInserter := testUsageInserter()
	clock := quartz.NewReal()
	pollDur := time.Duration(0)
	if ov == nil {
		ov = &overrides{}
	}
	if ov.ctx == nil {
		ctx, cancel := context.WithCancel(dbauthz.AsProvisionerd(context.Background()))
		t.Cleanup(cancel)
		ov.ctx = ctx
	}
	if ov.heartbeatInterval == 0 {
		ov.heartbeatInterval = testutil.IntervalMedium
	}
	if ov.deploymentValues != nil {
		deploymentValues = ov.deploymentValues
	}
	if ov.externalAuthConfigs != nil {
		externalAuthConfigs = ov.externalAuthConfigs
	}
	if ov.templateScheduleStore != nil {
		ttss := tss.Load()
		// keep the initial test value if the override hasn't set the atomic pointer.
		tss = ov.templateScheduleStore
		if tss.Load() == nil {
			swapped := tss.CompareAndSwap(nil, ttss)
			require.True(t, swapped)
		}
	}
	if ov.userQuietHoursScheduleStore != nil {
		tuqhss := uqhss.Load()
		// keep the initial test value if the override hasn't set the atomic pointer.
		uqhss = ov.userQuietHoursScheduleStore
		if uqhss.Load() == nil {
			swapped := uqhss.CompareAndSwap(nil, tuqhss)
			require.True(t, swapped)
		}
	}
	if ov.usageInserter != nil {
		tUsageInserter := usageInserter.Load()
		// keep the initial test value if the override hasn't set the atomic pointer.
		usageInserter = ov.usageInserter
		if usageInserter.Load() == nil {
			swapped := usageInserter.CompareAndSwap(nil, tUsageInserter)
			require.True(t, swapped)
		}
	}
	if ov.clock != nil {
		clock = ov.clock
	}
	auditPtr := &atomic.Pointer[audit.Auditor]{}
	var auditor audit.Auditor = audit.NewMock()
	if ov.auditor != nil {
		auditor = ov.auditor
	}
	auditPtr.Store(&auditor)
	pollDur = ov.acquireJobLongPollDuration
	var notifEnq notifications.Enqueuer
	if ov.notificationEnqueuer != nil {
		notifEnq = ov.notificationEnqueuer
	} else {
		notifEnq = notifications.NewNoopEnqueuer()
	}
	provisionerdLogger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: ignoreLogErrors})
	if ov.provisionerdLogger != nil {
		provisionerdLogger = *ov.provisionerdLogger
	}

	keyID := codersdk.ProvisionerKeyUUIDBuiltIn
	if ov.keyID != uuid.Nil {
		keyID = ov.keyID
		// The daemon's key_id is a foreign key to provisioner_keys, so a
		// non-reserved key must exist before the daemon is created.
		if !codersdk.IsReservedProvisionerKey(keyID) {
			dbgen.ProvisionerKey(t, db, database.ProvisionerKey{
				ID:             keyID,
				OrganizationID: defOrg.ID,
			})
		}
	}

	jobTypes := database.DefaultProvisionerDaemonJobTypes()
	if ov.jobTypes != nil {
		jobTypes = ov.jobTypes
	}
	apiVersion := proto.CurrentVersion.String()
	if ov.apiVersion != "" {
		apiVersion = ov.apiVersion
	}
	daemon, err := db.UpsertProvisionerDaemon(ov.ctx, database.UpsertProvisionerDaemonParams{
		Name:           "test",
		CreatedAt:      dbtime.Now(),
		Provisioners:   []database.ProvisionerType{database.ProvisionerTypeEcho},
		JobTypes:       jobTypes,
		Tags:           database.StringMap{},
		LastSeenAt:     sql.NullTime{},
		Version:        buildinfo.Version(),
		APIVersion:     apiVersion,
		OrganizationID: defOrg.ID,
		KeyID:          keyID,
	})
	require.NoError(t, err)

	prebuildsOrchestrator := ov.prebuildsOrchestrator
	if prebuildsOrchestrator == nil {
		prebuildsOrchestrator = agplprebuilds.DefaultReconciler
	}
	var op atomic.Pointer[agplprebuilds.ReconciliationOrchestrator]
	op.Store(&prebuildsOrchestrator)

	// Use an authz wrapped database for the server to ensure permission checks
	// work.
	authorizer := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())
	store := db
	if ov.wrapStore != nil {
		store = ov.wrapStore(db)
	}
	serverDB := dbauthz.New(store, authorizer, logger, coderdtest.AccessControlStorePointer())
	accessURL := ov.accessURL
	if accessURL == nil {
		accessURL = &url.URL{}
	}
	srv, err := provisionerdserver.NewServer(
		ov.ctx,
		apiVersion,
		accessURL,
		daemon.ID,
		defOrg.ID,
		provisionerdLogger,
		[]database.ProvisionerType{database.ProvisionerTypeEcho},
		daemon.JobTypes,
		provisionerdserver.Tags(daemon.Tags),
		serverDB,
		ps,
		provisionerdserver.NewAcquirer(
			ov.ctx,
			logger.Named("acquirer"),
			db,
			ps,
			provisionerdserver.WithClock(clock),
		),
		telemetry.NewNoop(),
		trace.NewNoopTracerProvider().Tracer("noop"),
		&atomic.Pointer[proto.QuotaCommitter]{},
		auditPtr,
		tss,
		uqhss,
		usageInserter,
		deploymentValues,
		provisionerdserver.Options{
			ExternalAuthConfigs:   externalAuthConfigs,
			Clock:                 clock,
			OIDCConfig:            &oauth2.Config{},
			AcquireJobLongPollDur: pollDur,
			HeartbeatInterval:     ov.heartbeatInterval,
			HeartbeatFn:           ov.heartbeatFn,
			KeyID:                 keyID,
			SessionCancel:         ov.sessionCancel,
			Authorizer:            authorizer,
		},
		notifEnq,
		&op,
		provisionerdserver.NewMetrics(logger),
		coderd.ReadExperiments(logger, deploymentValues.Experiments),
	)
	require.NoError(t, err)
	return srv, db, ps, daemon
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

var (
	errUnimplemented = xerrors.New("unimplemented")
	errClosed        = xerrors.New("closed")
)

type fakeStream struct {
	ctx        context.Context
	c          *sync.Cond
	closed     bool
	canceled   bool
	sendCalled bool
	job        *proto.AcquiredJob
}

func newFakeStream(ctx context.Context) *fakeStream {
	return &fakeStream{
		ctx: ctx,
		c:   sync.NewCond(&sync.Mutex{}),
	}
}

func (s *fakeStream) Send(j *proto.AcquiredJob) error {
	s.c.L.Lock()
	defer s.c.L.Unlock()
	s.sendCalled = true
	s.job = j
	s.c.Broadcast()
	return nil
}

func (s *fakeStream) Recv() (*proto.CancelAcquire, error) {
	s.c.L.Lock()
	defer s.c.L.Unlock()
	for !s.canceled && !s.closed {
		s.c.Wait()
	}
	if s.canceled {
		return &proto.CancelAcquire{}, nil
	}
	return nil, io.EOF
}

// Context returns the context associated with the stream. It is canceled
// when the Stream is closed and no more messages will ever be sent or
// received on it.
func (s *fakeStream) Context() context.Context {
	return s.ctx
}

// MsgSend sends the Message to the remote.
func (*fakeStream) MsgSend(drpc.Message, drpc.Encoding) error {
	return errUnimplemented
}

// MsgRecv receives a Message from the remote.
func (*fakeStream) MsgRecv(drpc.Message, drpc.Encoding) error {
	return errUnimplemented
}

// CloseSend signals to the remote that we will no longer send any messages.
func (*fakeStream) CloseSend() error {
	return errUnimplemented
}

// Close closes the stream.
func (s *fakeStream) Close() error {
	s.c.L.Lock()
	defer s.c.L.Unlock()
	s.closed = true
	s.c.Broadcast()
	return nil
}

func (s *fakeStream) waitForJob() (*proto.AcquiredJob, error) {
	s.c.L.Lock()
	defer s.c.L.Unlock()
	for !s.sendCalled && !s.closed {
		s.c.Wait()
	}
	if s.sendCalled {
		return s.job, nil
	}
	return nil, errClosed
}

func (s *fakeStream) cancel() {
	s.c.L.Lock()
	defer s.c.L.Unlock()
	s.canceled = true
	s.c.Broadcast()
}

// serveProvisionerDaemon serves the provisioner daemon server over an
// in-memory pipe and returns a connected client, mirroring how coderd serves
// in-memory provisioner daemons. This exercises the real DRPC streaming path
// instead of a hand-rolled mock stream.
func serveProvisionerDaemon(t *testing.T, srv proto.DRPCProvisionerDaemonServer) proto.DRPCProvisionerDaemonClient {
	t.Helper()
	clientPipe, serverPipe := drpcsdk.MemTransportPipe()
	t.Cleanup(func() {
		_ = clientPipe.Close()
		_ = serverPipe.Close()
	})
	mux := drpcmux.New()
	require.NoError(t, proto.DRPCRegisterProvisionerDaemon(mux, srv))
	server := drpcserver.NewWithOptions(mux, drpcserver.Options{
		Manager: drpcsdk.DefaultDRPCOptions(nil),
	})
	ctx, cancel := context.WithCancel(context.Background())
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = server.Serve(ctx, serverPipe)
	}()
	t.Cleanup(func() {
		cancel()
		<-closed
	})
	return proto.NewDRPCProvisionerDaemonClient(clientPipe)
}

// insertModuleFile inserts a system-created (CreatedBy=uuid.Nil) tar file and
// links it as the cached module files of a template version in the given
// organization, returning the file.
func insertModuleFile(t *testing.T, db database.Store, orgID uuid.UUID, data []byte) database.File {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	user := dbgen.User(t, db, database.User{})
	template := dbgen.Template(t, db, database.Template{
		OrganizationID: orgID,
		CreatedBy:      user.ID,
	})
	jobID := uuid.New()
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: orgID,
		CreatedBy:      user.ID,
		TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
		JobID:          jobID,
	})
	// Insert the file directly rather than via dbgen.File: the helper treats a
	// zero CreatedBy as "unset" and replaces it with a random UUID, but module
	// files must be system-created (CreatedBy=uuid.Nil) to match the handler's
	// metadata check.
	file, err := db.InsertFile(ctx, database.InsertFileParams{
		ID:        uuid.New(),
		Hash:      uuid.NewString(),
		CreatedAt: dbtime.Now(),
		CreatedBy: uuid.Nil,
		Mimetype:  "application/x-tar",
		Data:      data,
	})
	require.NoError(t, err)
	err = db.InsertTemplateVersionTerraformValuesByJobID(ctx, database.InsertTemplateVersionTerraformValuesByJobIDParams{
		JobID:             version.JobID,
		CachedPlan:        []byte("{}"),
		CachedModuleFiles: uuid.NullUUID{UUID: file.ID, Valid: true},
		UpdatedAt:         dbtime.Now(),
	})
	require.NoError(t, err)
	return file
}

// TestDownloadFile verifies that a provisioner daemon cannot download cached
// module archives belonging to other organizations (ANT-2026-22440), while
// still being able to download module files from its own organization.
func TestDownloadFile(t *testing.T) {
	t.Parallel()

	t.Run("RejectsOtherOrgModuleFile", func(t *testing.T) {
		t.Parallel()

		// The server is scoped to the default organization (org A).
		srv, db, _, daemon := setup(t, false, &overrides{
			externalAuthConfigs: []*externalauth.Config{{}},
		})
		ctx := testutil.Context(t, testutil.WaitMedium)
		client := serveProvisionerDaemon(t, srv)

		// Create a module file belonging to a different organization (org B).
		otherOrg := dbgen.Organization(t, db, database.Organization{})
		require.NotEqual(t, daemon.OrganizationID, otherOrg.ID)

		moduleData := make([]byte, sdkproto.ChunkSize*2)
		// crand.Read never returns an error as of Go 1.24.
		_, _ = crand.Read(moduleData)
		file := insertModuleFile(t, db, otherOrg.ID, moduleData)

		stream, err := client.DownloadFile(ctx, &proto.FileRequest{
			FileId:     file.ID.String(),
			UploadType: sdkproto.DataUploadType_UPLOAD_TYPE_MODULE_FILES,
		})
		require.NoError(t, err)

		// The handler must reject the cross-org download with an error rather
		// than streaming the file's contents.
		_, err = provisionersdk.HandleReceivingDataUpload(stream)
		require.Error(t, err)
		require.ErrorContains(t, err, "is not a modules file")
	})

	t.Run("AllowsSameOrgModuleFile", func(t *testing.T) {
		t.Parallel()

		// The server is scoped to the default organization (org A).
		srv, db, _, daemon := setup(t, false, &overrides{
			externalAuthConfigs: []*externalauth.Config{{}},
		})
		ctx := testutil.Context(t, testutil.WaitMedium)
		client := serveProvisionerDaemon(t, srv)

		moduleData := make([]byte, sdkproto.ChunkSize*2+512)
		// crand.Read never returns an error as of Go 1.24.
		_, _ = crand.Read(moduleData)
		file := insertModuleFile(t, db, daemon.OrganizationID, moduleData)

		stream, err := client.DownloadFile(ctx, &proto.FileRequest{
			FileId:     file.ID.String(),
			UploadType: sdkproto.DataUploadType_UPLOAD_TYPE_MODULE_FILES,
		})
		require.NoError(t, err)

		builder, err := provisionersdk.HandleReceivingDataUpload(stream)
		require.NoError(t, err)
		data, err := builder.Complete()
		require.NoError(t, err)
		require.Equal(t, moduleData, data)
	})
}

func TestWorkspaceSessionTokenName(t *testing.T) {
	t.Parallel()

	ownerID, workspaceID := uuid.New(), uuid.New()

	for _, tc := range []struct {
		name              string
		tokenName         string
		expectOwnerID     string
		expectWorkspaceID string
		expectOK          bool
	}{
		{
			name:              "valid",
			tokenName:         provisionerdserver.WorkspaceSessionTokenName(ownerID, workspaceID),
			expectOwnerID:     ownerID.String(),
			expectWorkspaceID: workspaceID.String(),
			expectOK:          true,
		},
		{
			name:              "missing suffix",
			tokenName:         fmt.Sprintf("%s_%s", ownerID, workspaceID),
			expectOwnerID:     uuid.Nil.String(),
			expectWorkspaceID: uuid.Nil.String(),
			expectOK:          false,
		},
		{
			name:              "only one uuid",
			tokenName:         fmt.Sprintf("%s_session_token", ownerID),
			expectOwnerID:     uuid.Nil.String(),
			expectWorkspaceID: uuid.Nil.String(),
			expectOK:          false,
		},
		{
			name:              "invalid",
			tokenName:         "invalid_invalid_session_token",
			expectOwnerID:     uuid.Nil.String(),
			expectWorkspaceID: uuid.Nil.String(),
			expectOK:          false,
		},
		{
			name:              "empty",
			tokenName:         "",
			expectOwnerID:     uuid.Nil.String(),
			expectWorkspaceID: uuid.Nil.String(),
			expectOK:          false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ownerID, workspaceID, ok := provisionerdserver.ParseWorkspaceSessionTokenName(tc.tokenName)
			require.Equal(t, tc.expectOwnerID, ownerID.String())
			require.Equal(t, tc.expectWorkspaceID, workspaceID.String())
			require.Equal(t, tc.expectOK, ok)
		})
	}
}
