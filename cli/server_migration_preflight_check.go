//go:build !slim

package cli

import (
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	"github.com/coder/coder/v2/coderd/database/awsiamrds"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) newMigrationPreflightCheckCommand() *serpent.Command {
	var (
		pgURL  string
		pgAuth string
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

			check, err := migrations.Preflight(ctx, logger, sqlDB)
			if err != nil {
				return xerrors.Errorf("migration preflight check: %w", err)
			}
			if err := check.Render(inv.Stdout); err != nil {
				return xerrors.Errorf("write output: %w", err)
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
	)
	return cmd
}
