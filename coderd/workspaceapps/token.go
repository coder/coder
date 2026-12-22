package workspaceapps

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/cryptokeys"
	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/codersdk"
)

// SignedToken is the struct data contained inside a workspace app JWE. It
// contains the details of the workspace app that the token is valid for to
// avoid database queries.
type SignedToken struct {
	jwtutils.RegisteredClaims
	// Request details.
	Request `json:"request"`

	UserID       uuid.UUID             `json:"user_id"`
	WorkspaceID  uuid.UUID             `json:"workspace_id"`
	AgentID      uuid.UUID             `json:"agent_id"`
	AppURL       string                `json:"app_url"`
	CORSBehavior codersdk.CORSBehavior `json:"cors_behavior"`
	// AdmittedLevel is the sharing level the user was admitted at. It is
	// "owner" when the workspace's own permissions admitted them, such as its
	// owner and users and groups it is shared with. Otherwise it is the app's
	// sharing level that admitted them. A coderd that doesn't set it issues
	// tokens without it, which callers must treat as shared. The JSON name
	// stays sharing_level for compatibility with workspace proxies.
	AdmittedLevel codersdk.WorkspaceAppSharingLevel `json:"sharing_level,omitempty"`
	// AppSharingLevel is the app's effective sharing level, whoever the
	// visitor is. Unlike AdmittedLevel, it is "public" for a public app even
	// when the workspace's own permissions admitted the visitor. It's empty
	// when an older coderd issued the token, and callers must then treat the
	// app as non-public and apply their most restrictive handling.
	AppSharingLevel codersdk.WorkspaceAppSharingLevel `json:"app_sharing_level,omitempty"`
	// AllowCrossOriginRequests carries coderd's
	// --dangerous-allow-cross-origin-app-requests setting, so workspace
	// proxies apply it without their own configuration.
	AllowCrossOriginRequests bool `json:"allow_cross_origin_requests,omitempty"`
}

// MatchesRequest returns true if the token matches the request. Any token that
// does not match the request should be considered invalid.
func (t SignedToken) MatchesRequest(req Request) bool {
	tokenBasePath := t.BasePath
	if !strings.HasSuffix(tokenBasePath, "/") {
		tokenBasePath += "/"
	}
	reqBasePath := req.BasePath
	if !strings.HasSuffix(reqBasePath, "/") {
		reqBasePath += "/"
	}

	return t.AccessMethod == req.AccessMethod &&
		tokenBasePath == reqBasePath &&
		t.Prefix == req.Prefix &&
		t.UsernameOrID == req.UsernameOrID &&
		t.WorkspaceNameOrID == req.WorkspaceNameOrID &&
		t.AgentNameOrID == req.AgentNameOrID &&
		t.AppSlugOrPort == req.AppSlugOrPort
}

// EncryptedAPIKeyPayload signs a browser in to the path apps of a workspace
// proxy access URL.
type EncryptedAPIKeyPayload struct {
	jwtutils.RegisteredClaims
	// Host is the host the payload may be redeemed on. Only the hostname is
	// compared: cookies are not isolated by port.
	Host   string `json:"host,omitempty"`
	APIKey string `json:"api_key"`
}

// Fill sets the payload's issuer, audience and validity window, and gives it
// a random ID so it can be redeemed once per server.
func (e *EncryptedAPIKeyPayload) Fill(now time.Time) {
	e.Issuer = "coderd"
	e.Audience = jwt.Audience{"wsproxy"}
	e.ID = uuid.NewString()
	e.Expiry = jwt.NewNumericDate(now.Add(time.Minute))
	e.NotBefore = jwt.NewNumericDate(now.Add(-time.Minute))
}

func (e EncryptedAPIKeyPayload) Validate(ex jwt.Expected) error {
	if e.NotBefore == nil {
		return xerrors.Errorf("not before is required")
	}

	ex.Issuer = "coderd"
	ex.AnyAudience = jwt.Audience{"wsproxy"}

	return e.RegisteredClaims.Validate(ex)
}

// ReplayExpiry returns the last time Validate accepts the payload, so a
// replay cache need not remember its ID any longer.
func (e EncryptedAPIKeyPayload) ReplayExpiry() time.Time {
	return e.Expiry.Time().Add(jwt.DefaultLeeway)
}

// PreviewSignInPayload signs a browser in to one preview host. Coderd
// mints it for the workspace owner, and the preview host trades it
// for a host-only cookie. Its audience differs from EncryptedAPIKeyPayload's,
// so neither payload is accepted as the other.
type PreviewSignInPayload struct {
	jwtutils.RegisteredClaims
	// Host is the preview host the payload signs in to.
	Host string `json:"host"`
	// APIKey is an application_connect API key of the workspace owner.
	APIKey string `json:"api_key"`
}

const previewSignInAudience = "coder_preview"

// Fill sets the payload's issuer and audience and makes it valid for one
// minute, plus up to one minute of clock leeway between coderd and the
// server that checks it.
func (p *PreviewSignInPayload) Fill(now time.Time) {
	p.Issuer = "coderd"
	p.Audience = jwt.Audience{previewSignInAudience}
	p.Expiry = jwt.NewNumericDate(now.Add(time.Minute))
	p.NotBefore = jwt.NewNumericDate(now.Add(-time.Minute))
}

// Validate checks the payload's issuer, audience and validity window.
func (p PreviewSignInPayload) Validate(ex jwt.Expected) error {
	if p.NotBefore == nil || p.Expiry == nil {
		return xerrors.New("not before and expiry are required")
	}
	ex.Issuer = "coderd"
	ex.AnyAudience = jwt.Audience{previewSignInAudience}
	return p.RegisteredClaims.Validate(ex)
}

// AppSignInPayload signs a browser in to the subdomain apps of one app
// wildcard. Coderd mints it, and only the wildcard's sign-in host (see
// appurl.SignInHostnameLabel) redeems it. That host serves no app content, so
// the API key never reaches an origin that a workspace controls. Its audience
// differs from the other payloads', so none is accepted as another.
type AppSignInPayload struct {
	jwtutils.RegisteredClaims
	// Host is the sign-in host the payload may be redeemed on. Only the
	// hostname is compared: cookies are not isolated by port, and a wildcard
	// app hostname matches any port.
	Host string `json:"host"`
	// RedirectURI is the app URL the sign-in host sends the browser to.
	RedirectURI string `json:"redirect_uri"`
	// APIKey is an application_connect API key of the signed-in user.
	APIKey string `json:"api_key"`
}

const (
	appSignInAudience = "coder_app_signin"
	// appSignInLifetime and appSignInLeeway keep the window in which a
	// leaked payload works short. The leeway covers a redeeming server whose
	// clock is ahead of the minting coderd's.
	appSignInLifetime = 30 * time.Second
	appSignInLeeway   = 30 * time.Second
)

// Fill sets the payload's issuer, audience, validity window and a random ID.
// NotBefore is a minute early, like the other payloads', so a server whose
// clock is behind coderd's accepts it. A payload does not exist before it is
// minted, so this does not lengthen the window in which a leaked one works.
func (p *AppSignInPayload) Fill(now time.Time) {
	p.Issuer = "coderd"
	p.Audience = jwt.Audience{appSignInAudience}
	p.ID = uuid.NewString()
	p.NotBefore = jwt.NewNumericDate(now.Add(-time.Minute))
	p.Expiry = jwt.NewNumericDate(now.Add(appSignInLifetime))
}

// Validate checks the payload's issuer, audience, ID and validity window.
func (p AppSignInPayload) Validate(ex jwt.Expected) error {
	if p.NotBefore == nil || p.Expiry == nil {
		return xerrors.New("not before and expiry are required")
	}
	if p.ID == "" {
		return xerrors.New("id is required")
	}
	if ex.Time.IsZero() {
		return xerrors.New("expected time is required")
	}
	ex.Issuer = "coderd"
	ex.AnyAudience = jwt.Audience{appSignInAudience}
	return jwt.Claims(p.RegisteredClaims).ValidateWithLeeway(ex, appSignInLeeway)
}

// ReplayExpiry returns the last time Validate accepts the payload, so a
// replay cache need not remember its ID any longer.
func (p AppSignInPayload) ReplayExpiry() time.Time {
	return p.Expiry.Time().Add(appSignInLeeway)
}

// FromRequest returns the signed token from the request, if it exists and is
// valid. The caller must check that the token matches the request.
func FromRequest(r *http.Request, mgr cryptokeys.SigningKeycache) (*SignedToken, bool) {
	// Get all signed app tokens from the request. This includes the query
	// parameter and all matching cookies sent with the request. If there are
	// somehow multiple signed app token cookies, we want to try all of them
	// (up to 4). The first one that is valid is used.
	//
	// Browsers will send all cookies in the request, even if there are multiple
	// with the same name on different paths.
	//
	// If using a query parameter the request MUST be a terminal request. We use
	// this to support cross-domain terminal access for the web terminal.
	var (
		tokens        = []string{}
		hasQueryParam = false
	)
	if q := r.URL.Query().Get(codersdk.SignedAppTokenQueryParameter); q != "" {
		hasQueryParam = true
		tokens = append(tokens, q)
	}
	for _, cookie := range r.Cookies() {
		if cookie.Name == codersdk.SignedAppTokenCookie {
			tokens = append(tokens, cookie.Value)
		}
	}

	if len(tokens) > 4 {
		tokens = tokens[:4]
	}

	ctx := r.Context()
	for _, tokenStr := range tokens {
		var token SignedToken
		err := jwtutils.Verify(ctx, mgr, tokenStr, &token, jwtutils.WithVerifyExpected(jwt.Expected{
			Time: time.Now(),
		}))
		if err == nil {
			req := token.Normalize()
			if hasQueryParam && req.AccessMethod != AccessMethodTerminal {
				// The request must be a terminal request if we're using a
				// query parameter.
				return nil, false
			}

			err := req.Check()
			if err == nil {
				// The request has a valid signed app token, which is a valid
				// token signed by us. The caller must check that it matches
				// the request.
				return &token, true
			}
		}
	}

	return nil, false
}
