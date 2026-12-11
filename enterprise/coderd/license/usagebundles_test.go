package license_test

import (
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
)

func TestUsagePublishingClaims(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		publishUsageData bool
		usageBundles     bool
		expectErr        error
	}{
		{name: "Neither"},
		{name: "PublishUsageData", publishUsageData: true},
		{name: "UsageBundles", usageBundles: true},
		{name: "Both", publishUsageData: true, usageBundles: true, expectErr: license.ErrUsagePublishingConflict},
	}

	parsers := map[string]func(string, map[string]ed25519.PublicKey) (*license.Claims, error){
		"ParseClaims":          license.ParseClaims,
		"ParseClaimsIgnoreNbf": license.ParseClaimsIgnoreNbf,
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// GenerateLicense refuses to build a license with both flags, so
			// sign the claims directly.
			now := time.Now()
			raw := coderdenttest.GenerateLicenseRaw(t, &license.Claims{
				RegisteredClaims: jwtutils.RegisteredClaims{
					ID:        uuid.NewString(),
					Issuer:    "test@testing.test",
					Expiry:    jwt.NewNumericDate(now.Add(time.Hour)),
					NotBefore: jwt.NewNumericDate(now.Add(-time.Minute)),
					IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
				},
				LicenseExpires:   jwt.NewNumericDate(now.Add(time.Hour)),
				AccountType:      license.AccountTypeSalesforce,
				AccountID:        "test-account-id",
				Version:          license.CurrentVersion,
				PublishUsageData: c.publishUsageData,
				UsageBundles:     c.usageBundles,
			})

			for parserName, parse := range parsers {
				claims, err := parse(raw, coderdenttest.Keys)
				if c.expectErr != nil {
					require.ErrorIs(t, err, c.expectErr, parserName)
					require.Nil(t, claims, parserName)
					continue
				}
				require.NoError(t, err, parserName)
				require.Equal(t, c.publishUsageData, claims.PublishUsageData, parserName)
				require.Equal(t, c.usageBundles, claims.UsageBundles, parserName)
			}
		})
	}
}
