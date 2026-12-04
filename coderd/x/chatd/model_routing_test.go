package chatd_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/codersdk"
)

func TestUserProviderAvailability(t *testing.T) {
	t.Parallel()

	available := chatprovider.ProviderAvailability{Available: true}
	missingKey := chatprovider.ProviderAvailability{UnavailableReason: codersdk.ChatModelProviderUnavailableMissingAPIKey}
	userKeyRequired := chatprovider.ProviderAvailability{UnavailableReason: codersdk.ChatModelProviderUnavailableReasonUserAPIKeyRequired}

	for _, tt := range []struct {
		name          string
		provider      database.AIProviderSummary
		userHasKey    bool
		allowUserKeys bool
		want          chatprovider.ProviderAvailability
	}{
		{name: "GatewayKey", provider: database.AIProviderSummary{HasKey: true}, want: available},
		{name: "KeylessAuth", provider: database.AIProviderSummary{KeylessAuth: true}, want: available},
		{name: "UserKey", userHasKey: true, allowUserKeys: true, want: available},
		{name: "UserKeyNotAllowed", userHasKey: true, want: missingKey},
		{name: "NoCredentials", want: missingKey},
		{name: "NoCredentialsUserKeysAllowed", allowUserKeys: true, want: userKeyRequired},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, chatd.UserProviderAvailability(tt.provider, tt.userHasKey, tt.allowUserKeys))
		})
	}
}
