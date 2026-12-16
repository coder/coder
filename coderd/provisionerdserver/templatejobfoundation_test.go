package provisionerdserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// templateJobKind is the job of a template version import or dry-run, and
// its name in the foundation line.
type templateJobKind struct {
	name    string
	jobType database.ProvisionerJobType
}

// attachedTemplate inserts a template of the foundation's organization that
// is attached to the foundation.
func (f pickUpFixture) attachedTemplate(ctx context.Context, t *testing.T, foundation database.Foundation) database.Template {
	t.Helper()

	template := dbgen.Template(t, f.db, database.Template{
		OrganizationID: foundation.OrganizationID,
		Provisioner:    database.ProvisionerTypeEcho,
		CreatedBy:      f.user.ID,
	})
	written, err := f.db.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
		FoundationID:        nullID(foundation.ID),
		UpdatedAt:           dbtime.Now(),
		ID:                  template.ID,
		CurrentFoundationID: uuid.NullUUID{},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, written)
	return template
}

// templateJob inserts a job of the kind, which waits for the fixture's daemon,
// for a new version of the daemon's organization that names the template.
// With no template the version names none.
func (f pickUpFixture) templateJob(t *testing.T, kind templateJobKind, templateID uuid.NullUUID) database.ProvisionerJob {
	t.Helper()

	version := dbgen.TemplateVersion(t, f.db, database.TemplateVersion{
		OrganizationID: f.daemon.OrganizationID,
		TemplateID:     templateID,
		CreatedBy:      f.user.ID,
	})
	var input any = provisionerdserver.TemplateVersionDryRunJob{TemplateVersionID: version.ID, WorkspaceName: "dry-run"}
	if kind.jobType == database.ProvisionerJobTypeTemplateVersionImport {
		input = provisionerdserver.TemplateVersionImportJob{TemplateID: templateID, TemplateVersionID: version.ID}
	}
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	return dbgen.ProvisionerJob(t, f.db, f.ps, database.ProvisionerJob{
		OrganizationID: f.daemon.OrganizationID,
		InitiatorID:    f.user.ID,
		Provisioner:    database.ProvisionerTypeEcho,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		FileID:         f.jobFile.ID,
		Type:           kind.jobType,
		Input:          raw,
		Tags:           f.daemon.Tags,
	})
}

// destroyed inserts a Destroy of the fixture's foundation that succeeded.
func (f pickUpFixture) destroyed(t *testing.T) {
	t.Helper()

	f.build(t, f.version, database.FoundationBuildTable{Action: database.FoundationBuildActionDestroy}, succeededFoundationJob())
}

// templateJobFields returns the foundation outputs and the metadata of the
// acquired job of a template version import or dry-run.
func templateJobFields(job *proto.AcquiredJob) ([]*sdkproto.FoundationOutput, *sdkproto.Metadata) {
	if templateImport := job.GetTemplateImport(); templateImport != nil {
		return templateImport.GetFoundationOutputs(), templateImport.GetMetadata()
	}
	dryRun := job.GetTemplateDryRun()
	return dryRun.GetFoundationOutputs(), dryRun.GetMetadata()
}

// requireNoLine requires that the job's log is empty.
func (f pickUpFixture) requireNoLine(ctx context.Context, t *testing.T, jobID uuid.UUID) {
	t.Helper()

	logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: jobID, CreatedAfter: 0})
	require.NoError(t, err)
	require.Empty(t, logs)
}

// templateReadFails is a store whose read of a template fails.
type templateReadFails struct {
	database.Store
	err error
}

func (s templateReadFails) GetTemplateByID(context.Context, uuid.UUID) (database.Template, error) {
	return database.Template{}, s.err
}

// summariesReadFails is a store whose read of foundation summaries fails.
type summariesReadFails struct {
	database.Store
	err error
}

func (s summariesReadFails) GetFoundationSummariesByIDs(context.Context, []uuid.UUID) ([]database.GetFoundationSummariesByIDsRow, error) {
	return nil, s.err
}

// latestApplyReadFails is a store whose read of a foundation's newest
// successful Apply fails.
type latestApplyReadFails struct {
	database.Store
	err error
}

func (s latestApplyReadFails) GetLatestSucceededFoundationApplyByFoundationID(context.Context, uuid.UUID) (database.FoundationBuild, error) {
	return database.FoundationBuild{}, s.err
}

// TestAcquireJob_TemplateJobFoundation covers what the job of a template
// version import or dry-run carries of a foundation when a daemon picks it
// up, and the line that its log gets.
func TestAcquireJob_TemplateJobFoundation(t *testing.T) {
	t.Parallel()

	kinds := []templateJobKind{
		{name: "import", jobType: database.ProvisionerJobTypeTemplateVersionImport},
		{name: "dry-run", jobType: database.ProvisionerJobTypeTemplateVersionDryRun},
	}

	// Each stored value is a text that the job holds only where it is sent.
	const (
		storedRegion = "stored-region-value"
		storedToken  = "stored-token-value"
	)
	output := func(name, typ string, sensitive bool, value string) *sdkproto.FoundationOutput {
		return &sdkproto.FoundationOutput{Name: name, Type: []byte(typ), Sensitive: sensitive, Value: []byte(value)}
	}
	encoded, err := foundations.EncodeOutputs([]*sdkproto.FoundationOutput{
		output("region", `"string"`, false, fmt.Sprintf("%q", storedRegion)),
		output("token", `"string"`, true, fmt.Sprintf("%q", storedToken)),
	})
	require.NoError(t, err)
	encodedNotSensitive, err := foundations.EncodeOutputs([]*sdkproto.FoundationOutput{
		output("region", `"string"`, false, fmt.Sprintf("%q", storedRegion)),
	})
	require.NoError(t, err)

	// The cases whose job is handed over with the foundation. line is a
	// format of the foundation's name, the build's number and the job's
	// name.
	handedOver := []struct {
		name string
		// setup inserts the foundation's builds, and returns the number of
		// the build that the line names.
		setup      func(t *testing.T, f pickUpFixture) int32
		outputs    []*sdkproto.FoundationOutput
		regionSent bool
		line       string
	}{
		{
			name: "Applied",
			setup: func(t *testing.T, f pickUpFixture) int32 {
				return f.applied(t, nil, encoded).BuildNumber
			},
			outputs: []*sdkproto.FoundationOutput{
				output("region", `"string"`, false, fmt.Sprintf("%q", storedRegion)),
				output("token", `"string"`, true, `""`),
			},
			regionSent: true,
			line:       `Foundation %[1]q: using the outputs of build %[2]d. Sensitive outputs have empty values.`,
		},
		{
			name: "AppliedWithNoSensitiveOutput",
			setup: func(t *testing.T, f pickUpFixture) int32 {
				return f.applied(t, nil, encodedNotSensitive).BuildNumber
			},
			outputs: []*sdkproto.FoundationOutput{
				output("region", `"string"`, false, fmt.Sprintf("%q", storedRegion)),
			},
			regionSent: true,
			line:       `Foundation %[1]q: using the outputs of build %[2]d.`,
		},
		{
			name: "AppliedWithNoOutputs",
			setup: func(t *testing.T, f pickUpFixture) int32 {
				return f.applied(t, nil, nil).BuildNumber
			},
			line: `Foundation %[1]q: build %[2]d stores no outputs.`,
		},
		{
			name: "Withdrawn",
			setup: func(t *testing.T, f pickUpFixture) int32 {
				applied := f.applied(t, nil, encoded)
				f.destroyed(t)
				return applied.BuildNumber
			},
			outputs: []*sdkproto.FoundationOutput{
				output("region", `"string"`, false, `""`),
				output("token", `"string"`, true, `""`),
			},
			line: `Foundation %[1]q: the foundation has no applied build. Using the outputs of build %[2]d with empty values.`,
		},
		{
			name: "WithdrawnWithNoOutputs",
			setup: func(t *testing.T, f pickUpFixture) int32 {
				applied := f.applied(t, nil, nil)
				f.destroyed(t)
				return applied.BuildNumber
			},
			line: `Foundation %[1]q: the foundation has no applied build, and build %[2]d stores no outputs.`,
		},
		{
			name: "NeverApplied",
			setup: func(*testing.T, pickUpFixture) int32 {
				return 0
			},
			line: `Foundation %[1]q: this %[3]s gets no outputs.`,
		},
	}

	// The cases whose job ends at pick-up because a read fails. The job's
	// error names the read, and the store's error goes to the log.
	readErr := xerrors.New("the row cannot be read")
	refused := []struct {
		name     string
		wrap     func(database.Store) database.Store
		outputs  []byte
		withdraw bool
		jobError string
		// importOnly is set for a read that the job of a dry-run makes
		// earlier: the read of its template version reads the template.
		importOnly bool
	}{
		{
			name:       "TemplateReadFails",
			wrap:       func(store database.Store) database.Store { return templateReadFails{Store: store, err: readErr} },
			jobError:   "get the template of the job",
			importOnly: true,
		},
		{
			name:     "FoundationReadFails",
			wrap:     func(store database.Store) database.Store { return foundationReadFails{Store: store, err: readErr} },
			jobError: "get the foundation of the job's template",
		},
		{
			name:     "SummaryReadFails",
			wrap:     func(store database.Store) database.Store { return summariesReadFails{Store: store, err: readErr} },
			jobError: "get the outputs of the foundation of the job's template",
		},
		{
			name:     "AppliedBuildReadFails",
			wrap:     func(store database.Store) database.Store { return foundationBuildReadFails{Store: store, err: readErr} },
			jobError: "get the outputs of the foundation of the job's template",
		},
		{
			name:     "NewestApplyReadFails",
			wrap:     func(store database.Store) database.Store { return latestApplyReadFails{Store: store, err: readErr} },
			withdraw: true,
			jobError: "get the outputs of the foundation of the job's template",
		},
		{
			name:     "OutputsReadFails",
			wrap:     func(store database.Store) database.Store { return outputsReadFails{Store: store, err: readErr} },
			jobError: "get the outputs of the foundation of the job's template",
		},
	}

	for _, kind := range kinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()

			for _, tc := range handedOver {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					f := newPickUpFixture(t, nil)
					ctx := testutil.Context(t, testutil.WaitShort)

					buildNumber := tc.setup(t, f)
					job := f.templateJob(t, kind, nullID(f.attachedTemplate(ctx, t, f.foundation).ID))
					published := jobLogNotifications(t, f.ps, job.ID)

					acquired := f.acquire(ctx, t)
					outputs, metadata := templateJobFields(acquired)
					require.Equal(t, f.foundation.ID.String(), metadata.GetFoundationId())
					require.Equal(t, f.foundation.Name, metadata.GetFoundationName())
					requireOutputs(t, tc.outputs, outputs)
					f.requireFoundationLine(ctx, t, job.ID, published, fmt.Sprintf(tc.line, f.foundation.Name, buildNumber, kind.name))

					// No stored sensitive value is anywhere in the job. With
					// no applied build no stored value is.
					raw, err := protobuf.Marshal(acquired)
					require.NoError(t, err)
					require.NotContains(t, string(raw), storedToken)
					if !tc.regionSent {
						require.NotContains(t, string(raw), storedRegion)
					}
				})
			}

			// A job carries no foundation, and its log gets no line, when it
			// has no template, when its template is attached to none, and
			// when its template is deleted.
			for name, template := range map[string]func(ctx context.Context, t *testing.T, f pickUpFixture) uuid.NullUUID{
				"NoTemplate": func(context.Context, *testing.T, pickUpFixture) uuid.NullUUID {
					return uuid.NullUUID{}
				},
				"NotAttached": func(_ context.Context, _ *testing.T, f pickUpFixture) uuid.NullUUID {
					return nullID(f.template.ID)
				},
				"DeletedTemplate": func(ctx context.Context, t *testing.T, f pickUpFixture) uuid.NullUUID {
					template := f.attachedTemplate(ctx, t, f.foundation)
					require.NoError(t, f.db.UpdateTemplateDeletedByID(ctx, database.UpdateTemplateDeletedByIDParams{
						ID:        template.ID,
						Deleted:   true,
						UpdatedAt: dbtime.Now(),
					}))
					return nullID(template.ID)
				},
			} {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					f := newPickUpFixture(t, nil)
					ctx := testutil.Context(t, testutil.WaitShort)

					f.applied(t, nil, encoded)
					job := f.templateJob(t, kind, template(ctx, t, f))

					outputs, metadata := templateJobFields(f.acquire(ctx, t))
					require.Empty(t, metadata.GetFoundationId())
					require.Empty(t, metadata.GetFoundationName())
					require.Empty(t, outputs)
					f.requireNoLine(ctx, t, job.ID)
				})
			}

			// A daemon below the version that added foundations is sent the
			// foundation and no outputs, and no build or outputs are read.
			// The store fails each of those reads.
			t.Run("DaemonWithoutFoundations", func(t *testing.T) {
				t.Parallel()
				notRead := xerrors.New("not read for this daemon")
				f := newPickUpFixture(t, &overrides{
					apiVersion: "1.20",
					wrapStore: func(store database.Store) database.Store {
						store = summariesReadFails{Store: store, err: notRead}
						store = foundationBuildReadFails{Store: store, err: notRead}
						store = latestApplyReadFails{Store: store, err: notRead}
						return outputsReadFails{Store: store, err: notRead}
					},
				})
				ctx := testutil.Context(t, testutil.WaitShort)

				f.applied(t, nil, encoded)
				job := f.templateJob(t, kind, nullID(f.attachedTemplate(ctx, t, f.foundation).ID))
				published := jobLogNotifications(t, f.ps, job.ID)

				outputs, metadata := templateJobFields(f.acquire(ctx, t))
				require.Equal(t, f.foundation.ID.String(), metadata.GetFoundationId())
				require.Equal(t, f.foundation.Name, metadata.GetFoundationName())
				require.Empty(t, outputs)
				f.requireFoundationLine(ctx, t, job.ID, published,
					fmt.Sprintf("Foundation %q: the provisioner daemon does not support foundations. This %s gets no outputs.", f.foundation.Name, kind.name))
			})

			// A template that is attached to a foundation of another
			// organization than the job ends the job, for a daemon of any
			// version.
			for name, apiVersion := range map[string]string{
				"OtherOrganization":                         "",
				"OtherOrganizationDaemonWithoutFoundations": "1.20",
			} {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					logSink := &recordingSlogSink{}
					logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
					f := newPickUpFixture(t, &overrides{apiVersion: apiVersion, provisionerdLogger: &logger})
					ctx := testutil.Context(t, testutil.WaitShort)

					otherOrg := dbgen.Organization(t, f.db, database.Organization{})
					otherFoundation, _ := f.newFoundation(t, otherOrg.ID, f.files)
					job := f.templateJob(t, kind, nullID(f.attachedTemplate(ctx, t, otherFoundation).ID))

					f.requireRefused(ctx, t, job.ID, "the job's template is attached to a foundation of another organization")
					requireLoggedError(t, logSink, slog.LevelError, "read the foundation of a template job", "of organization")
				})
			}

			for _, tc := range refused {
				if tc.importOnly && kind.jobType != database.ProvisionerJobTypeTemplateVersionImport {
					continue
				}
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					logSink := &recordingSlogSink{}
					logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
					f := newPickUpFixture(t, &overrides{provisionerdLogger: &logger, wrapStore: tc.wrap})
					ctx := testutil.Context(t, testutil.WaitShort)

					f.applied(t, nil, encoded)
					if tc.withdraw {
						f.destroyed(t)
					}
					job := f.templateJob(t, kind, nullID(f.attachedTemplate(ctx, t, f.foundation).ID))

					f.requireRefused(ctx, t, job.ID, tc.jobError)
					requireLoggedError(t, logSink, slog.LevelError, "read the foundation of a template job", readErr.Error())
				})
			}

			// Outputs that cannot be decoded end the job as a read that
			// fails does.
			t.Run("OutputsNotDecoded", func(t *testing.T) {
				t.Parallel()
				logSink := &recordingSlogSink{}
				logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
				f := newPickUpFixture(t, &overrides{provisionerdLogger: &logger})
				ctx := testutil.Context(t, testutil.WaitShort)

				f.applied(t, nil, []byte(`["region"]`))
				job := f.templateJob(t, kind, nullID(f.attachedTemplate(ctx, t, f.foundation).ID))

				f.requireRefused(ctx, t, job.ID, "get the outputs of the foundation of the job's template")
				requireLoggedError(t, logSink, slog.LevelError, "read the foundation of a template job", "parse outputs")
			})

			// A refusal that comes after the read of the foundation leaves no
			// line: the job is larger than drpcsdk.MaxMessageSize by its
			// files alone.
			t.Run("RefusedAfterTheRead", func(t *testing.T) {
				t.Parallel()
				f := newPickUpFixture(t, nil)
				ctx := testutil.Context(t, testutil.WaitShort)

				f.jobFile = dbgen.File(t, f.db, database.File{
					Hash:      uuid.NewString(),
					CreatedBy: f.user.ID,
					Data:      make([]byte, drpcsdk.MaxMessageSize),
				})
				f.applied(t, nil, encoded)
				job := f.templateJob(t, kind, nullID(f.attachedTemplate(ctx, t, f.foundation).ID))

				acquired, err := f.srv.AcquireJob(ctx, nil)
				require.ErrorContains(t, err, "payload was too big")
				require.Nil(t, acquired)
				f.requireNoLine(ctx, t, job.ID)
			})
		})
	}
}
