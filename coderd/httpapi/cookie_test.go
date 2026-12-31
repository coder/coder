package httpapi_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
)

func TestStripCoderCookies(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		Input  string
		Output string
	}{{
		"testing=hello; wow=test",
		"testing=hello; wow=test",
	}, {
		"coder_session_token=moo; wow=test",
		"wow=test",
	}, {
		"another_token=wow; coder_session_token=ok",
		"another_token=wow",
	}, {
		"coder_session_token=ok; oauth_state=wow; oauth_redirect=/",
		"",
	}, {
		"oauth_pkce_verifier=x; oauth_redirect_uri=x; coder_oauth_convert_jwt=x; wow=test",
		"wow=test",
	}, {
		"coder_path_app_session_token=ok; wow=test",
		"wow=test",
	}, {
		"coder_subdomain_app_session_token=ok; coder_subdomain_app_session_token_1234567890=ok; wow=test",
		"wow=test",
	}, {
		"coder_signed_app_token=ok; wow=test",
		"wow=test",
	}, {
		"coder_preview_session_token=x; wow=test",
		"wow=test",
	}, {
		"__Host-coder_preview_session_token=x; wow=test",
		"wow=test",
	}} {
		t.Run(tc.Input, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.Output, httpapi.StripCoderCookies(tc.Input))
		})
	}

	// Every cookie that can get the host prefix must be stripped in both forms.
	for _, name := range codersdk.HostPrefixedCookies() {
		for _, input := range []string{name + "=x; wow=test", "__Host-" + name + "=x; wow=test"} {
			t.Run(input, func(t *testing.T) {
				t.Parallel()
				require.Equal(t, "wow=test", httpapi.StripCoderCookies(input))
			})
		}
	}
}
