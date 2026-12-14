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

type EncryptedAPIKeyPayload struct {
	jwtutils.RegisteredClaims
	APIKey string `json:"api_key"`
}

func (e *EncryptedAPIKeyPayload) Fill(now time.Time) {
	e.Issuer = "coderd"
	e.Audience = jwt.Audience{"wsproxy"}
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

// PreviewSignInPayload signs a browser in to one preview host. Coderd
// mints it for the workspace owner, and the preview host trades it
// for a host-only cookie. Its audience differs from EncryptedAPIKeyPayload's
// and PreviewSessionToken's, so none of these JWE payloads is accepted as
// another.
type PreviewSignInPayload struct {
	jwtutils.RegisteredClaims
	// Host is the preview host the payload signs in to.
	Host string `json:"host"`
	// SessionToken is an encrypted PreviewSessionToken bound to the preview.
	SessionToken string `json:"api_key"` // json key kept for rolling upgrades
}

const (
	previewSignInAudience  = "coder_preview"
	previewSessionAudience = "coder_preview_session"
)

// PreviewSessionToken binds an application_connect API key to one preview in
// one workspace.
type PreviewSessionToken struct {
	jwtutils.RegisteredClaims
	APIKey      string    `json:"api_key"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	AgentName   string    `json:"agent_name"`
	PreviewSlug string    `json:"preview_slug"`
}

// Fill sets the token's issuer, audience, and validity window up to expiresAt.
func (p *PreviewSessionToken) Fill(now, expiresAt time.Time) {
	p.Issuer = "coderd"
	p.Audience = jwt.Audience{previewSessionAudience}
	p.Expiry = jwt.NewNumericDate(expiresAt)
	p.NotBefore = jwt.NewNumericDate(now.Add(-time.Minute))
}

// Validate checks the token's issuer, audience, validity window, and required
// preview binding fields.
func (p PreviewSessionToken) Validate(ex jwt.Expected) error {
	if p.NotBefore == nil || p.Expiry == nil {
		return xerrors.New("not before and expiry are required")
	}
	if p.APIKey == "" {
		return xerrors.New("api_key is required")
	}
	if p.WorkspaceID == uuid.Nil {
		return xerrors.New("workspace_id is required")
	}
	if p.AgentName == "" {
		return xerrors.New("agent_name is required")
	}
	if p.PreviewSlug == "" {
		return xerrors.New("preview_slug is required")
	}
	ex.Issuer = "coderd"
	ex.AnyAudience = jwt.Audience{previewSessionAudience}
	return p.RegisteredClaims.Validate(ex)
}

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
