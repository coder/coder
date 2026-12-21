//go:build !slim

package cli

import (
	"context"
	"database/sql"
	"flag"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	"github.com/coder/coder/v2/buildinfo"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/awsiamrds"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/coderd/telemetry"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) newMigrationPreflightCheckCommand() *serpent.Command {
	var (
		pgURL           string
		pgAuth          string
		telemetryEnable bool
		telemetryURL    url.URL
	)
	cmd := &serpent.Command{
		Use:   "migration-preflight-check",
		Short: "Show the pending database migrations and the tables they change, without applying them.",
		Handler: func(inv *serpent.Invocation) error {
			ctx, cancel := inv.SignalNotifyContext(inv.Context(), StopSignals...)
			defer cancel()
			logger := inv.Logger.AppendSinks(sloghuman.Sink(inv.Stderr))
			if r.verbose {
				logger = logger.Leveled(slog.LevelDebug)
			}

			dbURL, err := escapePostgresURLUserInfo(pgURL)
			if err != nil {
				return xerrors.Errorf("escaping postgres URL: %w", err)
			}
			sqlDriver := "postgres"
			if codersdk.PostgresAuth(pgAuth) == codersdk.PostgresAuthAWSIAMRDS {
				sqlDriver, err = awsiamrds.Register(ctx, sqlDriver)
				if err != nil {
					return xerrors.Errorf("register aws rds iam auth: %w", err)
				}
			}

			// Not ConnectToPostgres: it takes the migration lock and fails
			// when migrations are pending.
			sqlDB, err := openPostgres(ctx, logger, sqlDriver, dbURL)
			if err != nil {
				return xerrors.Errorf("connect to postgres: %w", err)
			}
			defer func() {
				_ = sqlDB.Close()
			}()

			check, checkErr := migrations.Preflight(ctx, logger, sqlDB)
			if checkErr == nil {
				if err := check.Render(inv.Stdout); err != nil {
					return xerrors.Errorf("write output: %w", err)
				}
			}
			if telemetryEnable {
				sendPreflightTelemetry(ctx, logger, sqlDB, &telemetryURL, preflightTelemetry(check, checkErr))
			}
			if checkErr != nil {
				return xerrors.Errorf("migration preflight check: %w", checkErr)
			}
			if check.Dirty {
				// Render printed the error.
				return ErrSilent
			}
			return nil
		},
	}
	cmd.Options.Add(
		serpent.Option{
			Name:        "Postgres Connection URL",
			Description: "URL of the PostgreSQL database of the Coder deployment.",
			Flag:        "postgres-url",
			Env:         "CODER_PG_CONNECTION_URL",
			Required:    true,
			Value:       serpent.StringOf(&pgURL),
		},
		serpent.Option{
			Name:        "Postgres Auth",
			Description: "Type of auth to use when connecting to postgres.",
			Flag:        "postgres-auth",
			Env:         "CODER_PG_AUTH",
			Default:     "password",
			Value:       serpent.EnumOf(&pgAuth, codersdk.PostgresAuthDrivers...),
		},
		serpent.Option{
			Name:        "Telemetry Enable",
			Description: "Send a short summary of the check to Coder when the deployment has telemetry turned on.",
			Flag:        "telemetry",
			Env:         "CODER_TELEMETRY_ENABLE",
			// Off in tests, so a test sends only when it passes --telemetry.
			Default: strconv.FormatBool(flag.Lookup("test.v") == nil),
			Value:   serpent.BoolOf(&telemetryEnable),
		},
		serpent.Option{
			Name:        "Telemetry URL",
			Description: "URL to send telemetry.",
			Flag:        "telemetry-url",
			Env:         "CODER_TELEMETRY_URL",
			Hidden:      true,
			Default:     "https://telemetry.coder.com",
			Value:       serpent.URLOf(&telemetryURL),
		},
	)
	return cmd
}

// preflightTelemetry converts the check to a telemetry record. When the
// check returns an error, the record has only CoderVersion and Result.
func preflightTelemetry(check migrations.PreflightCheck, checkErr error) telemetry.MigrationPreflightCheck {
	record := telemetry.MigrationPreflightCheck{CoderVersion: buildinfo.Version()}
	switch {
	case checkErr != nil:
		record.Result = telemetry.MigrationPreflightResultError
	case check.Conditions.MigrationLockHeld:
		record.Result = telemetry.MigrationPreflightResultLockHeld
		record.Conditions.MigrationLockHeld = new(true)
	case check.Dirty:
		record.Result = telemetry.MigrationPreflightResultDirty
		record.FromVersion = new(int64(check.FromVersion))
		record.Conditions.MigrationLockHeld = new(false)
	default:
		record.Result = telemetry.MigrationPreflightResultOK
		// 0 for an empty database, as in the migration attempts.
		record.FromVersion = new(int64(max(check.FromVersion, 0)))
		record.TargetVersion = new(int64(check.TargetVersion))
		record.PendingCount = new(int64(check.PendingCount))
		record.Conditions.MigrationLockHeld = new(false)
		record.Conditions.VersionMismatchDetected = new(len(check.Conditions.ConnectedVersions) > 1)
	}
	return record
}

// sendPreflightTelemetry sends the record when the deployment has telemetry
// enabled. Failures are logged and don't change the result of the check.
func sendPreflightTelemetry(ctx context.Context, logger slog.Logger, sqlDB *sql.DB, serverURL *url.URL, record telemetry.MigrationPreflightCheck) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	db := database.New(sqlDB)
	item, err := db.GetTelemetryItem(ctx, string(telemetry.TelemetryItemKeyTelemetryEnabled))
	if err != nil {
		logger.Debug(ctx, "read telemetry enabled item", slog.Error(err))
		return
	}
	if item.Value != "true" {
		logger.Debug(ctx, "telemetry is not enabled for the deployment")
		return
	}
	deploymentID, err := db.GetDeploymentID(ctx)
	if err != nil {
		logger.Debug(ctx, "read deployment id", slog.Error(err))
		return
	}

	// Its own pool, as in telemetry.New.
	client := &http.Client{}
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		client.Transport = transport.Clone()
	}
	defer client.CloseIdleConnections()
	err = telemetry.SubmitSnapshot(ctx, client, serverURL, &telemetry.Snapshot{
		DeploymentID:             deploymentID,
		MigrationPreflightChecks: []telemetry.MigrationPreflightCheck{record},
	})
	if err != nil {
		logger.Debug(ctx, "submit telemetry", slog.Error(err))
	}
}
