//go:build !slim

package cli

import (
	"fmt"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/cryptorand"
	"github.com/coder/serpent"
)

// setupTokenMinLength is the shortest setup token an operator may
// supply. 24 letters and digits is about 142 bits.
const setupTokenMinLength = 24

// resolveSetupToken decides whether this start requires a setup token.
// It returns the token and a notice for the access URL box that tells
// the operator how to find it. Both are "" when no token is required.
//
// The token is resolved without the database so that the access URL box
// can be printed before startup logs. coderd only checks the token when
// it creates the first user, so a token on a deployment that already
// has users is unused.
//
// revive:disable-next-line:flag-parameter // The caller knows whether it opened a tunnel, and this function owns the decision.
func resolveSetupToken(inv *serpent.Invocation, supplied string, onTunnel bool) (token string, notice string, err error) {
	if !onTunnel {
		// A silent no-op would let an operator believe the first user
		// is protected when it is not.
		if supplied != "" {
			cliui.Warnf(inv.Stderr, "--setup-token is ignored because an access URL is set. "+
				"A setup token is required only on a try.coder.app tunnel. "+
				"To create the first user before the server can be reached, run coder server create-admin-user.")
		}
		return "", "", nil
	}

	// A supplied token is not printed back. The operator already has
	// it, and a script that starts the server would copy it into its log.
	if supplied != "" {
		if len(supplied) < setupTokenMinLength {
			return "", "", xerrors.Errorf("--setup-token must be at least %d characters", setupTokenMinLength)
		}
		return supplied, "Setup token: set with --setup-token or CODER_SETUP_TOKEN", nil
	}

	token, err = cryptorand.String(32)
	if err != nil {
		return "", "", xerrors.Errorf("generate setup token: %w", err)
	}
	return token, fmt.Sprintf("Setup token: %s", cliui.Code(token)), nil
}
