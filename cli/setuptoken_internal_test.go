//go:build !slim

package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/serpent"
)

func TestResolveSetupToken(t *testing.T) {
	t.Parallel()

	const supplied = "0123456789abcdefghijklmn"

	tests := []struct {
		name       string
		supplied   string
		onTunnel   bool
		wantToken  func(t *testing.T, token string)
		wantNotice string
		wantStderr string
		wantErr    string
	}{
		{
			name:     "TunnelGeneratesToken",
			onTunnel: true,
			wantToken: func(t *testing.T, token string) {
				require.Len(t, token, 32)
			},
			wantNotice: "Setup token: ",
		},
		{
			name:     "TunnelWithSuppliedTokenUsesItWithoutPrintingIt",
			supplied: supplied,
			onTunnel: true,
			wantToken: func(t *testing.T, token string) {
				require.Equal(t, supplied, token)
			},
			wantNotice: "set with --setup-token or CODER_SETUP_TOKEN",
		},
		{
			name:      "AccessURLRequiresNoToken",
			wantToken: requireNoToken,
		},
		{
			name:       "AccessURLIgnoresSuppliedTokenWithWarning",
			supplied:   supplied,
			wantToken:  requireNoToken,
			wantStderr: "run coder server create-admin-user",
		},
		{
			name:     "TunnelRefusesShortSuppliedToken",
			supplied: "tooshort",
			onTunnel: true,
			wantErr:  "--setup-token must be at least 24 characters",
		},
		{
			name:       "AccessURLIgnoresShortSuppliedTokenWithWarning",
			supplied:   "tooshort",
			wantToken:  requireNoToken,
			wantStderr: "--setup-token is ignored because an access URL is set.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			inv := &serpent.Invocation{Stdout: &stdout, Stderr: &stderr}

			token, notice, err := resolveSetupToken(inv, tt.supplied, tt.onTunnel)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			tt.wantToken(t, token)

			// The caller renders the notice, so nothing goes to stdout.
			require.Empty(t, stdout.String())
			if tt.wantNotice == "" {
				require.Empty(t, notice)
			} else {
				require.Contains(t, notice, tt.wantNotice)
			}
			if tt.wantStderr == "" {
				require.Empty(t, stderr.String())
			} else {
				require.Contains(t, stderr.String(), tt.wantStderr)
			}
			if tt.supplied != "" {
				require.NotContains(t, notice+stderr.String(), tt.supplied)
			} else if token != "" {
				require.Contains(t, notice, "Setup token: "+token)
			}
		})
	}

	t.Run("EachStartGeneratesADifferentToken", func(t *testing.T) {
		t.Parallel()

		var tokens []string
		for range 2 {
			var out bytes.Buffer
			token, _, err := resolveSetupToken(&serpent.Invocation{Stdout: &out, Stderr: &out}, "", true)
			require.NoError(t, err)
			tokens = append(tokens, token)
		}
		require.NotEqual(t, tokens[0], tokens[1])
	})
}

func requireNoToken(t *testing.T, token string) {
	require.Empty(t, token)
}
