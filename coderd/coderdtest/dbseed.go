package coderdtest

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/cryptokeys"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/rbac/rolestore"
	"github.com/coder/coder/v2/coderd/webpush"
)

// seededTemplateVersion changes the seeded template name. Increment it when
// seedDatabase writes different rows.
const seededTemplateVersion = 1

// seededTemplateName names the database template that seedDatabase builds.
// The name includes the ISO week, so a template is at most a week old when a
// test copies it. The rotator replaces a crypto key an hour before
// cryptokeys.DefaultKeyDuration runs out, so a week-old key is still current.
func seededTemplateName(now time.Time) string {
	year, week := now.UTC().ISOWeek()
	return fmt.Sprintf("coderd_v%d_%dw%02d", seededTemplateVersion, year, week)
}

// seedDatabase writes the rows that coderd and NewOptions write on startup
// when they are missing: a crypto key for every feature the rotator manages,
// the system role permissions and the VAPID keys. Servers that start on a
// copy find the rows and skip those writes. If the rows go stale, for example
// because the system role permissions changed, startup writes them again.
//
// The deployment ID is not seeded, so that every test database keeps its own.
func seedDatabase(ctx context.Context, db database.Store) error {
	logger := slog.Make()

	// StartRotator inserts the missing keys before it returns. Canceling the
	// context stops the rotation loop it starts.
	rotatorCtx, cancel := context.WithCancel(ctx)
	cryptokeys.StartRotator(rotatorCtx, logger, db)
	cancel()
	keys, err := db.GetCryptoKeys(ctx)
	if err != nil {
		return xerrors.Errorf("get crypto keys: %w", err)
	}
	for _, feature := range cryptokeys.DefaultRotatedFeatures() {
		found := false
		for _, key := range keys {
			if key.Feature == feature {
				found = true
				break
			}
		}
		if !found {
			return xerrors.Errorf("rotator did not insert a %s crypto key", feature)
		}
	}

	if err := rolestore.ReconcileSystemRoles(ctx, logger, db); err != nil {
		return xerrors.Errorf("reconcile system roles: %w", err)
	}

	if _, err := webpush.New(ctx, &logger, db, "http://example.com"); err != nil {
		return xerrors.Errorf("create VAPID keys: %w", err)
	}
	return nil
}
