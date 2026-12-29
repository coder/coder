package provider

import (
	"context"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/config"
	aibheaders "github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/intercept/awssig"
	"github.com/coder/coder/v2/aibridge/utils"
)

// claudePlatformTransport authenticates both Messages SDK and passthrough
// requests after client-header sanitization and key selection.
type claudePlatformTransport struct {
	inner  http.RoundTripper
	cfg    config.AWSClaudePlatform
	logger slog.Logger
	// creds is loaded lazily so BYOK and pooled requests do not consult AWS.
	creds aws.CredentialsProvider
	// passthrough marks a transport whose requests keep the client's headers.
	// Bridged requests arrive with client headers already cleaned.
	passthrough bool
}

var _ http.RoundTripper = (*claudePlatformTransport)(nil)

func newLazyAWSCredentials(region string) aws.CredentialsProvider {
	return aws.NewCredentialsCache(aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
		// SignMiddleware bounds each request's wait for credentials.
		// The shared AWS cache refreshes independently of caller deadlines,
		// so configuration loading needs its own timeout.
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cfg, err := buildAWSCredentials(ctx, awsCredentialSpec{Region: region})
		if err != nil {
			return aws.Credentials{}, xerrors.Errorf("build claude platform AWS credentials: %w", err)
		}
		return cfg.Credentials.Retrieve(ctx)
	}))
}

func (t *claudePlatformTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// SDK and passthrough requests arrive with any user or pooled key already
	// applied. Bridged proxy requests use the preflight decision instead.
	var sign utils.SDKMiddleware
	if req.Header.Get(aibheaders.AuthHeaderXAPIKey) == "" && req.Header.Get(aibheaders.AuthHeaderAuthorization) == "" {
		sign = t.signer()
	}
	return t.roundTripWithAuth(t.inner, req, sign)
}

func (t *claudePlatformTransport) signer() utils.SDKMiddleware {
	return awssig.SignMiddleware(t.creds, t.cfg.Region, config.ClaudePlatformSigningService)
}

func (t *claudePlatformTransport) roundTripWithAuth(inner http.RoundTripper, req *http.Request, sign utils.SDKMiddleware) (*http.Response, error) {
	//nolint:bodyclose // the response is returned to the caller, which closes it.
	return awssig.RoundTrip(inner, req, func(req *http.Request, next utils.SDKMiddlewareNext) (*http.Response, error) {
		// Set the required workspace header from provider
		// configuration, overwriting anything the client sent.
		req.Header.Set(aibheaders.HeaderAnthropicWorkspaceID, t.cfg.WorkspaceID)

		if sign == nil {
			t.logger.Debug(req.Context(), "claude platform authentication", slog.F("auth_path", "existing_credential"))
			return next(req)
		}

		t.logger.Debug(req.Context(), "claude platform authentication", slog.F("auth_path", "aws_sigv4"))
		if t.passthrough {
			// The signer would otherwise sign and send the client's signing
			// headers. Bridged requests must keep theirs: an actor header may
			// be configured under the same prefix.
			aibheaders.RemoveAWSSigningHeaders(req.Header)
		}
		return sign(req, next)
	})
}
