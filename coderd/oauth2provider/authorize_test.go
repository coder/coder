package oauth2provider_test

import (
	"context"
	"database/sql"
	"html"
	htmltemplate "html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/oauth2provider"
	"github.com/coder/coder/v2/coderd/oauth2provider/oauth2providertest"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/site"
	"github.com/coder/coder/v2/testutil"
)

func TestOAuthConsentFormIncludesCSRFToken(t *testing.T) {
	t.Parallel()

	const csrfFieldValue = "csrf-field-value"
	req := httptest.NewRequest(http.MethodGet, "https://coder.com/oauth2/authorize", nil)
	rec := httptest.NewRecorder()

	site.RenderOAuthAllowPage(rec, req, site.RenderOAuthAllowData{
		AppName:      "Test OAuth App",
		CancelURI:    htmltemplate.URL("https://coder.com/cancel"),
		DashboardURL: "https://coder.com/",
		CSRFToken:    csrfFieldValue,
		Username:     "test-user",
		// The page refuses to render a grant carrying no permission.
		Scopes: []string{"workspace:ssh"},
	})

	require.Equal(t, http.StatusOK, rec.Result().StatusCode)
	body := rec.Body.String()
	assert.Contains(t, body, `name="csrf_token"`)
	assert.Contains(t, body, `value="`+csrfFieldValue+`"`)
	assert.Contains(t, body, `id="allow-form"`)
	assert.Contains(t, body, `id="cancel-link"`)
}

func TestOAuthConsentFormStatesNegotiatedScope(t *testing.T) {
	t.Parallel()

	record := func(t *testing.T, scopes []string, unrestricted bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://coder.com/oauth2/authorize", nil)
		rec := httptest.NewRecorder()
		site.RenderOAuthAllowPage(rec, req, site.RenderOAuthAllowData{
			AppName:      "Test OAuth App",
			CancelURI:    htmltemplate.URL("https://coder.com/cancel"),
			DashboardURL: "https://coder.com/",
			CSRFToken:    "csrf-field-value",
			Username:     "test-user",
			Scopes:       scopes,
			Unrestricted: unrestricted,
		})
		return rec
	}

	render := func(t *testing.T, scopes []string, unrestricted bool) string {
		t.Helper()
		rec := record(t, scopes, unrestricted)
		require.Equal(t, http.StatusOK, rec.Result().StatusCode)
		return rec.Body.String()
	}

	t.Run("NarrowScopeListed", func(t *testing.T) {
		t.Parallel()

		body := render(t, []string{"workspace:ssh", "template:read"}, false)
		assert.Contains(t, body, "workspace:ssh")
		assert.Contains(t, body, "template:read")
		assert.NotContains(t, body, "full access",
			"a scoped grant must not be described as full access")
		// Both roles read as redundant markup, but WebKit drops implicit list
		// semantics under `list-style: none`.
		assert.Contains(t, body, `role="list"`)
		assert.Contains(t, body, `role="listitem"`)
		// The submit and cancel handlers hide the list by this id.
		assert.Contains(t, body, `id="scope-list"`)
		assert.Contains(t, body, `id="scope-disclaimer"`)
		assert.Contains(t, body, `id="allow-form"`)
		assert.Contains(t, body, `id="cancel-link"`)
	})

	t.Run("UnrestrictedStaysFullAccess", func(t *testing.T) {
		t.Parallel()

		body := render(t, nil, true)
		assert.Contains(t, body, "full access")
		assert.NotContains(t, body, `id="scope-list"`)
		assert.NotContains(t, body, `id="scope-disclaimer"`)
	})

	// Unreachable today; the guard is for a future caller computing the grant
	// itself. An empty grant is the opposite of an unrestricted one, so falling
	// back to the length of Scopes would describe it as full access.
	t.Run("EmptyScopesAreRefused", func(t *testing.T) {
		t.Parallel()

		rec := record(t, []string{}, false)
		require.Equal(t, http.StatusInternalServerError, rec.Result().StatusCode)
		body := rec.Body.String()
		assert.NotContains(t, body, "full access")
		assert.NotContains(t, body, `id="allow-form"`)
		assert.NotContains(t, body, `id="scope-list"`)
	})

	// A guard written against one spelling would let the other through.
	t.Run("NilScopesAreRefused", func(t *testing.T) {
		t.Parallel()

		rec := record(t, nil, false)
		require.Equal(t, http.StatusInternalServerError, rec.Result().StatusCode)
		assert.NotContains(t, rec.Body.String(), `id="allow-form"`)
	})
}

const (
	scopeInCatalog     = "coder:workspaces.access"
	scopeAlsoInCatalog = "coder:templates.build"
	scopeOutOfCatalog  = "some_removed_scope"
	// In the catalog, but scopeInCatalog grants template:read, never
	// template:update.
	scopeOutOfAllowlist = "template:update"
)

const (
	appCallbackURL = "https://example.com/callback"
	authorizeState = "test-authorize-state"
)

func TestOAuth2AuthorizeScopeNegotiation(t *testing.T) {
	t.Parallel()

	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{
		Database: db,
		Pubsub:   pubsub,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	// Only one code exists per app/user pair, so each sub-test needs its own app.
	seedApp := func(t *testing.T, appScope sql.NullString) database.OAuth2ProviderApp {
		t.Helper()
		return dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
			Name:        testutil.GetRandomName(t),
			CallbackURL: appCallbackURL,
			Scope:       appScope,
		})
	}

	t.Run("OutOfAllowlistRejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog, Valid: true})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), scopeInCatalog+" "+scopeOutOfAllowlist)
		defer resp.Body.Close()

		requireInvalidScope(t, resp, reasonScopeNotAllowed)
	})

	t.Run("UnlistedScopeCoveredByAllowlistGranted", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog, Valid: true})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "workspace:ssh")
		defer resp.Body.Close()

		require.Equal(t, "workspace:ssh", persistedCodeScope(ctx, t, db, resp))
	})

	t.Run("UnknownScopeRejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog, Valid: true})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "not_a_real_scope")
		defer resp.Body.Close()

		requireInvalidScope(t, resp, reasonUnknownScope)
	})

	t.Run("RetiredScopeDroppedNotGranted", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "task:* "+scopeInCatalog)
		defer resp.Body.Close()

		require.Equal(t, scopeInCatalog, persistedCodeScope(ctx, t, db, resp))
	})

	t.Run("OmittedScopeDefaultsToAllowlist", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		allowlist := scopeInCatalog + " " + scopeAlsoInCatalog
		app := seedApp(t, sql.NullString{String: allowlist, Valid: true})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "")
		defer resp.Body.Close()

		require.Equal(t, allowlist, persistedCodeScope(ctx, t, db, resp))
	})

	t.Run("LegacyAliasPersistedCanonically", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "all")
		defer resp.Body.Close()

		require.Equal(t, string(database.ApiKeyScopeCoderAll), persistedCodeScope(ctx, t, db, resp))
	})

	t.Run("DuplicateRequestedScopePersistedOnce", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog, Valid: true})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), scopeInCatalog+" "+scopeInCatalog)
		defer resp.Body.Close()

		require.Equal(t, scopeInCatalog, persistedCodeScope(ctx, t, db, resp))
	})

	// NULL comes from admin-created apps, '' from DCR apps that sent no scope.
	t.Run("NullAndEmptyAllowlistGrantUnrestricted", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		nullApp := seedApp(t, sql.NullString{})
		emptyApp := seedApp(t, sql.NullString{String: "", Valid: true})

		nullResp := authorizeRequest(ctx, t, client, http.MethodPost, nullApp.ID.String(), "")
		defer nullResp.Body.Close()
		emptyResp := authorizeRequest(ctx, t, client, http.MethodPost, emptyApp.ID.String(), "")
		defer emptyResp.Body.Close()

		nullScope := persistedCodeScope(ctx, t, db, nullResp)
		emptyScope := persistedCodeScope(ctx, t, db, emptyResp)
		require.Equal(t, string(database.ApiKeyScopeCoderAll), nullScope)
		require.Equal(t, nullScope, emptyScope)
	})

	t.Run("StaleAllowlistEntryDroppedNotGranted", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog + " " + scopeOutOfCatalog, Valid: true})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "")
		defer resp.Body.Close()

		require.Equal(t, scopeInCatalog, persistedCodeScope(ctx, t, db, resp))
	})

	t.Run("AllowlistFilteringToEmptyRejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: "openid profile email", Valid: true})
		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "")
		defer resp.Body.Close()

		requireInvalidScope(t, resp, reasonNoGrantableScope)
	})

	t.Run("ConsentPageNotRenderedForInvalidScope", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog, Valid: true})

		resp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), scopeInCatalog+" "+scopeOutOfAllowlist)
		defer resp.Body.Close()
		requireInvalidScope(t, resp, reasonScopeNotAllowed)
	})

	t.Run("ConsentPageStatesNegotiatedScope", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog, Valid: true})

		resp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), "workspace:ssh")
		defer resp.Body.Close()

		body := readBody(t, resp)
		require.Contains(t, body, `id="allow-form"`, "the consent page must render")
		require.Contains(t, body, "workspace:ssh")
		require.NotContains(t, body, "full access",
			"a scoped grant must not be described as full access")
		// The allowlist covers workspace:ssh and more, so listing it would
		// satisfy every assertion above while overstating the grant.
		require.NotContains(t, body, scopeInCatalog,
			"the consent page must state the negotiated scope, not the app's allowlist")
	})

	t.Run("ConsentPageStatesFullAccessWhenUnrestricted", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{})

		resp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), "")
		defer resp.Body.Close()

		body := readBody(t, resp)
		require.Contains(t, body, `id="allow-form"`, "the consent page must render")
		require.Contains(t, body, "full access")
		require.NotContains(t, body, string(database.ApiKeyScopeCoderAll),
			"an unrestricted grant must not be stated to a user as a scope name")
	})

	// RFC 6749 §4.1.2.1 returns state only if the request carried one, and an
	// empty state is not the same as no state.
	t.Run("OmittedStateNotEchoed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog, Valid: true})
		query := authorizeQuery(t, app.ID.String(), "not_a_real_scope")
		query.Del("state")

		resp := sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
		defer resp.Body.Close()

		require.Equal(t, http.StatusFound, resp.StatusCode)
		location, err := url.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
		// So the case cannot pass on a redirect that failed earlier.
		require.Equal(t, string(codersdk.OAuth2ErrorCodeInvalidScope), location.Query().Get("error"))
		require.False(t, location.Query().Has("state"),
			"a client that sent no state must not receive an empty one")
	})

	// redirect_uri validation running first is what keeps the rejection
	// redirect above from being reachable with a request-supplied URI.
	t.Run("MismatchedRedirectURINotRedirected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedApp(t, sql.NullString{String: scopeInCatalog, Valid: true})

		for _, method := range []string{http.MethodGet, http.MethodPost} {
			query := authorizeQuery(t, app.ID.String(), "not_a_real_scope")
			query.Set("redirect_uri", "https://not-the-registered-callback.example/cb")

			resp := sendAuthorizeRequest(ctx, t, client, method, query)
			defer resp.Body.Close()

			require.Equal(t, http.StatusBadRequest, resp.StatusCode,
				"%s: an unregistered redirect_uri must fail on Coder", method)
			require.Empty(t, resp.Header.Get("Location"),
				"%s: the user must not be redirected to a URI the app did not register", method)
			// The request also carries an invalid scope, so this pins which
			// guard rejected it first.
			require.Contains(t, readBody(t, resp), "must match",
				"%s: the rejection must come from redirect_uri validation", method)
		}

		// Positive control: the same handler still renders the consent page.
		okResp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), scopeInCatalog)
		defer okResp.Body.Close()
		require.Equal(t, http.StatusOK, okResp.StatusCode)
		require.Contains(t, readBody(t, okResp), `id="allow-form"`)
	})

	// The request also carries a scope the app cannot be granted, so the
	// rejection redirect is the write that would otherwise fire. This is a test
	// of ordering, not of the scheme check alone.
	t.Run("DangerousCallbackSchemeNotRedirected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
			Name:        testutil.GetRandomName(t),
			CallbackURL: "javascript:alert(1)",
			Scope:       sql.NullString{String: scopeInCatalog, Valid: true},
		})

		getResp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), scopeOutOfAllowlist)
		defer getResp.Body.Close()
		// 500, not 400: the request is well formed, the stored row is not.
		require.Equal(t, http.StatusInternalServerError, getResp.StatusCode)
		require.Empty(t, getResp.Header.Get("Location"),
			"GET: a dangerous scheme must never reach a Location header")
		getBody := readBody(t, getResp)
		require.Contains(t, getBody, "Invalid Redirect URI",
			"GET: the failure must name the redirect URI, not the scope")
		require.NotContains(t, getBody, "javascript:",
			"GET: the scheme must not reach the page as a link either")

		postResp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), scopeOutOfAllowlist)
		defer postResp.Body.Close()
		require.Equal(t, http.StatusInternalServerError, postResp.StatusCode)
		require.Empty(t, postResp.Header.Get("Location"),
			"POST: a dangerous scheme must never reach a Location header")
		postBody := readBody(t, postResp)
		require.Contains(t, postBody, string(codersdk.OAuth2ErrorCodeServerError))
		require.Contains(t, postBody, "registered redirect URIs is not usable",
			"POST: the failure must name the redirect URI, not just the error class")
	})

	// The other half of the same class: a stored callback that does not even
	// parse. Registration rejects it, so reaching this needs a row that bypassed
	// registration, which is exactly what the scheme case above also assumes.
	t.Run("UnparsableCallbackNotRedirected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const unparsable = "http://a b"
		app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
			Name:        testutil.GetRandomName(t),
			CallbackURL: unparsable,
			Scope:       sql.NullString{String: scopeInCatalog, Valid: true},
		})

		getResp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), scopeInCatalog)
		defer getResp.Body.Close()
		require.Equal(t, http.StatusInternalServerError, getResp.StatusCode)
		getBody := readBody(t, getResp)
		require.Contains(t, getBody, "Invalid Redirect URI",
			"GET: the failure must name the redirect URI")
		require.NotContains(t, getBody, unparsable,
			"GET: the Go parse error carries the stored URL, which must not reach the page")

		postResp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), scopeInCatalog)
		defer postResp.Body.Close()
		require.Equal(t, http.StatusInternalServerError, postResp.StatusCode)
		postBody := readBody(t, postResp)
		require.Contains(t, postBody, string(codersdk.OAuth2ErrorCodeServerError))
		require.Contains(t, postBody, "registered redirect URIs is not usable",
			"POST: nothing was validated, so the description must not blame the query")
	})

	// The trap the constructor exists to close: a request that both fails the
	// parser and belongs to an app whose registered scheme is rejected. Parser
	// failures now redirect, so a scheme checked after parsing would be checked
	// too late.
	t.Run("DangerousCallbackSchemeOutranksParseFailure", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
			Name:        testutil.GetRandomName(t),
			CallbackURL: "javascript:alert(1)",
			Scope:       sql.NullString{String: scopeInCatalog, Valid: true},
		})

		for _, method := range []string{http.MethodGet, http.MethodPost} {
			query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
			query.Set("code_challenge", "tooshort")

			resp := sendAuthorizeRequest(ctx, t, client, method, query)
			defer resp.Body.Close()

			require.Equal(t, http.StatusInternalServerError, resp.StatusCode,
				"%s: the unusable registration outranks the client's own mistake", method)
			require.Empty(t, resp.Header.Get("Location"),
				"%s: a dangerous scheme must never reach a Location header", method)
			require.NotContains(t, readBody(t, resp), "javascript:",
				"%s: the scheme must not reach the response body either", method)
		}
	})

	// A registered callback may carry its own state=, and the cancel link, the
	// success redirect, and the error redirect write onto it separately.
	t.Run("CallbackQueryParamsReplacedNotAppended", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const presetState = "callback-preset-state"
		app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
			Name:        testutil.GetRandomName(t),
			CallbackURL: appCallbackURL + "?state=" + presetState,
			Scope:       sql.NullString{String: scopeInCatalog, Valid: true},
		})

		getResp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), "")
		defer getResp.Body.Close()
		require.Equal(t, http.StatusOK, getResp.StatusCode)
		require.NotContains(t, readBody(t, getResp), presetState,
			"the cancel link must carry the request's state, not the registered one as well")

		postResp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "")
		defer postResp.Body.Close()
		require.Equal(t, http.StatusFound, postResp.StatusCode)
		location, err := url.Parse(postResp.Header.Get("Location"))
		require.NoError(t, err)
		require.Equal(t, []string{authorizeState}, location.Query()["state"],
			"the success redirect must carry exactly one state")

		errResp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), scopeOutOfAllowlist)
		defer errResp.Body.Close()
		require.Equal(t, http.StatusFound, errResp.StatusCode)
		errLocation, err := url.Parse(errResp.Header.Get("Location"))
		require.NoError(t, err)
		// So the arm cannot pass on a redirect that failed earlier.
		require.Equal(t, string(codersdk.OAuth2ErrorCodeInvalidScope), errLocation.Query().Get("error"))
		require.Equal(t, []string{authorizeState}, errLocation.Query()["state"],
			"the error redirect must carry exactly one state")
	})

	// Registration checks the scheme and rejects fragments, so a callback can be
	// registered with error= or code= already in its query.
	t.Run("RegisteredResponseParamsDroppedRestRetained", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
			Name:        testutil.GetRandomName(t),
			CallbackURL: appCallbackURL + "?tenant=acme&error=preset&code=preset",
			Scope:       sql.NullString{String: scopeInCatalog, Valid: true},
		})

		postResp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "")
		defer postResp.Body.Close()
		require.Equal(t, http.StatusFound, postResp.StatusCode)
		location, err := url.Parse(postResp.Header.Get("Location"))
		require.NoError(t, err)
		success := location.Query()
		require.Empty(t, success.Get("error"),
			"a client reading error first would discard the code this response carries")
		require.NotEqual(t, "preset", success.Get("code"),
			"the code must be the one just issued, not the registered value")
		require.NotEmpty(t, success.Get("code"))
		require.Equal(t, "acme", success.Get("tenant"),
			"§3.1.2 requires retaining the rest of the registered query")

		errResp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), scopeOutOfAllowlist)
		defer errResp.Body.Close()
		require.Equal(t, http.StatusFound, errResp.StatusCode)
		errLocation, err := url.Parse(errResp.Header.Get("Location"))
		require.NoError(t, err)
		failure := errLocation.Query()
		require.Equal(t, string(codersdk.OAuth2ErrorCodeInvalidScope), failure.Get("error"))
		require.Empty(t, failure.Get("code"),
			"a rejected request must not appear to carry a code")
		require.Equal(t, "acme", failure.Get("tenant"))
	})
}

// An app created through the admin API (not seeded directly at the database
// layer, and not DCR-registered) narrows a request the same way any other app
// does, once its allowlist is set through PostOAuth2ProviderApp.
func TestOAuth2AuthorizeAdminCreatedAppAllowlist(t *testing.T) {
	t.Parallel()

	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{
		Database: db,
		Pubsub:   pubsub,
	})
	_ = coderdtest.CreateFirstUser(t, client)
	ctx := testutil.Context(t, testutil.WaitLong)

	//nolint:gocritic // OAuth2 app management requires owner permission.
	app, err := client.PostOAuth2ProviderApp(ctx, codersdk.PostOAuth2ProviderAppRequest{
		Name:        "admin-created-app-allowlist",
		CallbackURL: appCallbackURL,
		Scope:       scopeInCatalog,
	})
	require.NoError(t, err)

	t.Run("OutOfAllowlistRejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), scopeOutOfAllowlist)
		defer resp.Body.Close()

		requireInvalidScope(t, resp, reasonScopeNotAllowed)
	})

	t.Run("OmittedScopeDefaultsToAllowlist", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "")
		defer resp.Body.Close()

		require.Equal(t, scopeInCatalog, persistedCodeScope(ctx, t, db, resp))
	})
}

// The app is inserted directly to model one registered before registration
// narrowed the scope list to the catalog. Authorization must reject it rather
// than grant a scope dbauthz cannot evaluate.
func TestOAuth2AuthorizeDCRScopeCompatibility(t *testing.T) {
	t.Parallel()

	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{
		Database: db,
		Pubsub:   pubsub,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	legacy := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
		Name:                  testutil.GetRandomName(t),
		CallbackURL:           appCallbackURL,
		RedirectUris:          []string{appCallbackURL},
		DynamicallyRegistered: sql.NullBool{Bool: true, Valid: true},
		Scope:                 sql.NullString{String: "openid profile email", Valid: true},
	})
	clientID := legacy.ID.String()

	t.Run("RequestingRegisteredScopeRejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		resp := authorizeRequest(ctx, t, client, http.MethodPost, clientID, "openid")
		defer resp.Body.Close()

		requireInvalidScope(t, resp, reasonUnknownScope)
	})

	t.Run("OmittingScopeRejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		resp := authorizeRequest(ctx, t, client, http.MethodPost, clientID, "")
		defer resp.Body.Close()

		requireInvalidScope(t, resp, reasonNoGrantableScope)
	})

	t.Run("RejectionWithholdsTheRegisteredScopes", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		resp := authorizeRequest(ctx, t, client, http.MethodGet, clientID, "")
		defer resp.Body.Close()
		requireInvalidScope(t, resp, reasonNoGrantableScope)

		location, err := url.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
		require.NotContains(t, location.Query().Get("error_description"), "openid profile email",
			"a stored allowlist may predate validation and stays server-side; the reason alone tells the client what to change")
	})
}

func TestOAuth2AuthorizeErrorsReachTheClient(t *testing.T) {
	t.Parallel()

	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{
		Database: db,
		Pubsub:   pubsub,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	seedAppInCatalog := func(t *testing.T) database.OAuth2ProviderApp {
		t.Helper()
		return dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
			Name:        testutil.GetRandomName(t),
			CallbackURL: appCallbackURL,
			Scope:       sql.NullString{String: scopeInCatalog, Valid: true},
		})
	}

	// Every response type but code is unsupported, whether or not the SDK has a
	// constant for it, so the client gets one answer for one mistake.
	t.Run("UnsupportedResponseTypeRedirected", func(t *testing.T) {
		t.Parallel()

		app := seedAppInCatalog(t)
		for _, responseType := range []string{"token", "id_token", "code id_token", "not_a_response_type"} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				t.Run(responseType+"/"+method, func(t *testing.T) {
					t.Parallel()
					ctx := testutil.Context(t, testutil.WaitLong)

					query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
					query.Set("response_type", responseType)

					resp := sendAuthorizeRequest(ctx, t, client, method, query)
					defer resp.Body.Close()

					requireAuthorizeErrorRedirect(t, resp,
						codersdk.OAuth2ErrorCodeUnsupportedResponseType, "Only response_type=code is supported")
				})
			}
		}
	})

	// RFC 8707 §2 names the authorization endpoint, so a bad resource gets the
	// same invalid_target the token endpoint already gives it. Only when it is
	// the sole failure: a client retrying on invalid_target must not be sent
	// back with a second field still broken.
	t.Run("MalformedResourceRedirected", func(t *testing.T) {
		t.Parallel()

		app := seedAppInCatalog(t)
		for _, tc := range []struct {
			name   string
			mutate func(url.Values)
			code   codersdk.OAuth2ErrorCode
		}{
			{
				name:   "ResourceAlone",
				mutate: func(url.Values) {},
				code:   codersdk.OAuth2ErrorCodeInvalidTarget,
			},
			{
				name:   "ResourceAndCodeChallenge",
				mutate: func(q url.Values) { q.Set("code_challenge", "tooshort") },
				code:   codersdk.OAuth2ErrorCodeInvalidRequest,
			},
		} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				t.Run(tc.name+"/"+method, func(t *testing.T) {
					t.Parallel()
					ctx := testutil.Context(t, testutil.WaitLong)

					query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
					query.Set("resource", "not-an-absolute-uri")
					tc.mutate(query)

					resp := sendAuthorizeRequest(ctx, t, client, method, query)
					defer resp.Body.Close()

					requireAuthorizeErrorRedirect(t, resp, tc.code, "absolute URI")
				})
			}
		}
	})

	// The parser reports every field at once, so these all arrive as
	// invalid_request with the offending fields named in the description.
	// Explicit as well as omitted redirect_uri, since the two take different
	// paths through the parser.
	t.Run("RejectedParametersRedirected", func(t *testing.T) {
		t.Parallel()

		app := seedAppInCatalog(t)
		for _, tc := range []struct {
			name        string
			mutate      func(url.Values)
			description string
		}{
			{
				name:        "MalformedCodeChallenge",
				mutate:      func(q url.Values) { q.Set("code_challenge", "tooshort") },
				description: "43 to 128 characters",
			},
		} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				for _, redirectURI := range []string{"", appCallbackURL} {
					name := tc.name + "/" + method
					if redirectURI != "" {
						name += "ExplicitRedirectURI"
					}
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						ctx := testutil.Context(t, testutil.WaitLong)

						query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
						tc.mutate(query)
						if redirectURI != "" {
							query.Set("redirect_uri", redirectURI)
						}

						resp := sendAuthorizeRequest(ctx, t, client, method, query)
						defer resp.Body.Close()

						requireAuthorizeErrorRedirect(t, resp,
							codersdk.OAuth2ErrorCodeInvalidRequest, tc.description)
					})
				}
			}
		}
	})

	// The client developer reads this string, so each failing field has to be
	// separable from the next.
	t.Run("DescriptionNamesEachFailingField", func(t *testing.T) {
		t.Parallel()

		app := seedAppInCatalog(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
		query.Add("scope", scopeInCatalog)
		query.Set("resource", "https://api.example.com/#section")

		resp := sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
		defer resp.Body.Close()

		requireAuthorizeErrorRedirect(t, resp, codersdk.OAuth2ErrorCodeInvalidRequest, "; ")

		location, err := url.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
		description := location.Query().Get("error_description")
		require.Contains(t, description, "scope: Query param")
		require.Contains(t, description, "resource: must be an absolute URI without fragment")
		require.NotContains(t, description, "field:",
			"field and detail are Coder's own parser labels, meaningless to the client")
	})

	// The description echoes what the client sent, so its length is the
	// client's to choose and a Location header would carry all of it.
	t.Run("LongDescriptionTruncated", func(t *testing.T) {
		t.Parallel()

		app := seedAppInCatalog(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		query := authorizeQuery(t, app.ID.String(), "coder:"+strings.Repeat("a", 20000))

		resp := sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
		defer resp.Body.Close()

		requireAuthorizeErrorRedirect(t, resp, codersdk.OAuth2ErrorCodeInvalidScope, "(truncated)")

		location, err := url.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
		require.Less(t, len(location.Query().Get("error_description")), 4096)
	})

	// OAuth 2.1 §3.1 requires unrecognized parameters to be ignored, so the
	// nonce and prompt an OIDC client sends must not fail the request.
	t.Run("UnrecognizedParametersIgnored", func(t *testing.T) {
		t.Parallel()

		app := seedAppInCatalog(t)

		t.Run(http.MethodGet, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
			addUnrecognizedParams(query)

			resp := sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
			defer resp.Body.Close()

			require.Equal(t, http.StatusOK, resp.StatusCode,
				"an ignored parameter must still reach the consent page")
		})

		t.Run(http.MethodPost, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
			addUnrecognizedParams(query)

			resp := sendAuthorizeRequest(ctx, t, client, http.MethodPost, query)
			defer resp.Body.Close()

			require.Equal(t, http.StatusFound, resp.StatusCode)
			location, err := url.Parse(resp.Header.Get("Location"))
			require.NoError(t, err)
			require.NotEmpty(t, location.Query().Get("code"),
				"an ignored parameter must not withhold the authorization code")
			require.Empty(t, location.Query().Get("error"))
		})
	})

	// A redirect URI the parser could not use is the §4.1.2.1 carve-out: there
	// is no callback worth trusting, so the answer stays on this server.
	t.Run("UnparseableRedirectURINotRedirected", func(t *testing.T) {
		t.Parallel()

		app := seedAppInCatalog(t)
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			t.Run(method, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
				query.Set("redirect_uri", "://not-a-url")

				resp := sendAuthorizeRequest(ctx, t, client, method, query)
				defer resp.Body.Close()

				require.Equal(t, http.StatusBadRequest, resp.StatusCode)
				require.Empty(t, resp.Header.Get("Location"),
					"a redirect URI that did not parse must not become a destination")
			})
		}
	})

	// GET as well as POST, since the consent page must not render for a method the
	// POST will refuse. Explicit as well as omitted redirect_uri, since the two
	// take different paths through the parser.
	t.Run("InvalidPKCEMethodRedirected", func(t *testing.T) {
		t.Parallel()

		app := seedAppInCatalog(t)
		for _, tc := range []struct {
			name        string
			method      string
			redirectURI string
		}{
			{"GET", http.MethodGet, ""},
			{"GETExplicitRedirectURI", http.MethodGet, appCallbackURL},
			{"POST", http.MethodPost, ""},
			{"POSTExplicitRedirectURI", http.MethodPost, appCallbackURL},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				query := authorizeQuery(t, app.ID.String(), scopeInCatalog)
				query.Set("code_challenge_method", "plain")
				if tc.redirectURI != "" {
					query.Set("redirect_uri", tc.redirectURI)
				}

				resp := sendAuthorizeRequest(ctx, t, client, tc.method, query)
				defer resp.Body.Close()

				requireAuthorizeErrorRedirect(t, resp,
					codersdk.OAuth2ErrorCodeInvalidRequest, "use 'S256'")
			})
		}
	})

	t.Run("CancelLinkCarriesAccessDenied", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		app := seedAppInCatalog(t)
		resp := authorizeRequest(ctx, t, client, http.MethodGet, app.ID.String(), scopeInCatalog)
		defer resp.Body.Close()

		require.Equal(t, http.StatusOK, resp.StatusCode)
		body := readBody(t, resp)

		cancel := cancelLinkFromConsentPage(t, body)
		require.Equal(t, appCallbackURL, cancel.Scheme+"://"+cancel.Host+cancel.Path,
			"canceling must return the user to the app's registered callback")
		query := cancel.Query()
		require.Equal(t, string(codersdk.OAuth2ErrorCodeAccessDenied), query.Get("error"))
		require.Equal(t, authorizeState, query.Get("state"))
		require.Empty(t, query.Get("code"), "declining must not issue a code")
	})
}

// The consent page is a Go template with no test seam, so the href has to be
// read back out of the rendered HTML.
func cancelLinkFromConsentPage(t *testing.T, body string) *url.URL {
	t.Helper()

	_, rest, ok := strings.Cut(body, `id="cancel-link" href="`)
	require.True(t, ok, "consent page has no cancel link")
	href, _, ok := strings.Cut(rest, `"`)
	require.True(t, ok, "cancel link href is unterminated")

	cancel, err := url.Parse(html.UnescapeString(href))
	require.NoError(t, err)
	return cancel
}

func TestOAuth2AuthorizeSessionCeiling(t *testing.T) {
	t.Parallel()

	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{
		Database: db,
		Pubsub:   pubsub,
	})
	user := coderdtest.CreateFirstUser(t, client)
	app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
		Name:        testutil.GetRandomName(t),
		CallbackURL: appCallbackURL,
	})

	t.Run("ProviderTokenCannotGrantConsent", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		caller := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{})
		key, token := dbgen.APIKey(t, db, database.APIKey{
			UserID: user.UserID, LoginType: database.LoginTypeOAuth2ProviderApp,
		})
		dbgen.OAuth2ProviderAppToken(t, db, database.OAuth2ProviderAppToken{
			AppID: caller.ID, APIKeyID: key.ID, UserID: user.UserID,
		})
		session := codersdk.New(client.URL, codersdk.WithSessionToken(token))
		resp := authorizeRequest(ctx, t, session, http.MethodPost, app.ID.String(), "")
		defer resp.Body.Close()
		requireAuthorizeErrorRedirect(t, resp, codersdk.OAuth2ErrorCodeAccessDenied, "OAuth2 provider")
	})

	sessions := map[string]struct {
		req    codersdk.CreateTokenRequest
		reason string
	}{
		"ScopedSessionRefused": {
			req:    codersdk.CreateTokenRequest{Scopes: []codersdk.APIKeyScope{codersdk.APIKeyScopeCoderWorkspacesAccess}},
			reason: reasonBeyondSession,
		},
		"RestrictedAllowListRefused": {
			req: codersdk.CreateTokenRequest{AllowList: []codersdk.APIAllowListTarget{
				codersdk.AllowTypeTarget(codersdk.ResourceOauth2AppCodeToken),
				codersdk.AllowResourceTarget(codersdk.ResourceWorkspace, uuid.New()),
			}},
			reason: reasonSessionAllowList,
		},
	}
	for name, tc := range sessions {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			token, err := client.CreateToken(ctx, codersdk.Me, tc.req)
			require.NoError(t, err)
			session := codersdk.New(client.URL, codersdk.WithSessionToken(token.Key))
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				resp := authorizeRequest(ctx, t, session, method, app.ID.String(), "")
				requireInvalidScope(t, resp, tc.reason)
				resp.Body.Close()
			}
		})
	}
}

// authorizeQuery builds a well-formed /oauth2/authorize query. Callers varying
// another parameter mutate the result before sending it.
func authorizeQuery(t *testing.T, clientID, scope string) url.Values {
	t.Helper()

	_, challenge := oauth2providertest.GeneratePKCE(t)
	query := url.Values{}
	query.Set("client_id", clientID)
	query.Set("response_type", "code")
	query.Set("state", authorizeState)
	query.Set("code_challenge", challenge)
	query.Set("code_challenge_method", "S256")
	if scope != "" {
		query.Set("scope", scope)
	}
	return query
}

// addUnrecognizedParams adds parameters neither OAuth2 endpoint reads. Both
// endpoints' tests use it, so the same extras are accepted at both. The quoted
// key proves a name containing a double quote is accepted rather than 400'd;
// TestExtractTokenRequest_UnrecognizedParametersLogged pins that the log sink
// escapes it.
func addUnrecognizedParams(q url.Values) {
	q.Set("nonce", "n-0S6_WzA2Mj")
	q.Set("prompt", "consent")
	q.Set(`we"ird`, "1")
}

// authorizeRequest issues an /oauth2/authorize request without following
// redirects, so a successful POST surfaces as a 302 carrying the code.
func authorizeRequest(ctx context.Context, t *testing.T, client *codersdk.Client, method, clientID, scope string) *http.Response {
	t.Helper()

	return sendAuthorizeRequest(ctx, t, client, method, authorizeQuery(t, clientID, scope))
}

func sendAuthorizeRequest(ctx context.Context, t *testing.T, client *codersdk.Client, method string, query url.Values) *http.Response {
	t.Helper()

	authURL, err := url.Parse(client.URL.String() + "/oauth2/authorize")
	require.NoError(t, err)
	authURL.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, method, authURL.String(), nil)
	require.NoError(t, err)
	req.Header.Set(codersdk.SessionTokenHeader, client.SessionToken())

	httpClient := &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := httpClient.Do(req)
	require.NoError(t, err)
	return resp
}

// persistedCodeScope returns the scope stored on the issued code, which is what
// the token exchange later reads.
func persistedCodeScope(ctx context.Context, t *testing.T, db database.Store, resp *http.Response) string {
	t.Helper()

	require.Equal(t, http.StatusFound, resp.StatusCode)
	location, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)

	formatted := location.Query().Get("code")
	require.NotEmpty(t, formatted, "authorization did not issue a code")

	parsed, err := oauth2provider.ParseFormattedSecret(formatted)
	require.NoError(t, err)

	code, err := db.GetOAuth2ProviderAppCodeByPrefix(ctx, []byte(parsed.Prefix))
	require.NoError(t, err)
	return code.Scope
}

// The rejection reasons from authorize.go, each unique to one branch. The wire
// carries only the rendered description, so these stand in for errors.Is.
var (
	reasonUnknownScope     = oauth2provider.ReasonUnknownScope
	reasonNoGrantableScope = oauth2provider.ReasonNoGrantableScope
	reasonScopeNotAllowed  = oauth2provider.ReasonScopeNotAllowed
	reasonBeyondSession    = oauth2provider.ReasonBeyondSession
	reasonSessionAllowList = oauth2provider.ReasonSessionAllowList
)

func requireAuthorizeErrorRedirect(t *testing.T, resp *http.Response, wantCode codersdk.OAuth2ErrorCode, wantDescription string) {
	t.Helper()

	require.Equal(t, http.StatusFound, resp.StatusCode)

	location, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, appCallbackURL, location.Scheme+"://"+location.Host+location.Path,
		"the error must go to the app's registered callback and nowhere else")

	query := location.Query()
	require.Equal(t, string(wantCode), query.Get("error"))
	require.Contains(t, query.Get("error_description"), wantDescription,
		"the rejection must come from the branch this case covers")
	// Every §4.1.2.1 description is built at one chokepoint, so asserting the
	// charset here covers each branch that reaches this helper.
	for _, r := range query.Get("error_description") {
		require.True(t, r == 0x20 || r == 0x21 || (r >= 0x23 && r <= 0x5B) || (r >= 0x5D && r <= 0x7E),
			"error_description carries %q, outside the NQSCHAR set RFC 6749 Appendix A permits", r)
	}
	require.Equal(t, authorizeState, query.Get("state"),
		"the client cannot correlate the failure with its request without its state")
	require.Empty(t, query.Get("code"), "a rejected request must not issue a code")
}

func requireInvalidScope(t *testing.T, resp *http.Response, wantReason string) {
	t.Helper()

	requireAuthorizeErrorRedirect(t, resp, codersdk.OAuth2ErrorCodeInvalidScope, wantReason)
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(body)
}

// RFC 8252 §7.3: a native app registers a loopback redirect URI without a port
// and presents whichever port it bound at runtime.
func TestOAuth2AuthorizeLoopbackRedirectPort(t *testing.T) {
	t.Parallel()

	client := coderdtest.New(t, nil)
	_ = coderdtest.CreateFirstUser(t, client)
	oauth2providertest.EnableDCR(t, client)

	const port = "53219"

	// Registers a public client on http://<host>/callback and authorizes with
	// http://<host>:53219/callback. Returns what the exchange needs.
	authorize := func(ctx context.Context, t *testing.T, host string) (clientID, presented, code, verifier string) {
		t.Helper()

		app := oauth2providertest.RegisterPublicClient(t, client, "loopback", "http://"+host+"/callback")
		presented = "http://" + host + ":" + port + "/callback"

		verifier, challenge := oauth2providertest.GeneratePKCE(t)
		query := authorizeQuery(t, app.ClientID, "")
		query.Set("code_challenge", challenge)
		query.Set("redirect_uri", presented)

		get := sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
		defer get.Body.Close()
		body := readBody(t, get)
		require.Equal(t, http.StatusOK, get.StatusCode, body)
		require.Equal(t, host+":"+port, cancelLinkFromConsentPage(t, body).Host,
			"the cancel link must go to the presented port")

		post := sendAuthorizeRequest(ctx, t, client, http.MethodPost, query)
		defer post.Body.Close()
		require.Equal(t, http.StatusFound, post.StatusCode, readBody(t, post))
		location, err := url.Parse(post.Header.Get("Location"))
		require.NoError(t, err)
		require.Equal(t, host+":"+port, location.Host, "the code must go to the presented port")
		require.Equal(t, "/callback", location.Path)
		require.Equal(t, authorizeState, location.Query().Get("state"))
		code = location.Query().Get("code")
		require.NotEmpty(t, code, "authorization did not issue a code")
		return app.ClientID, presented, code, verifier
	}

	exchange := func(ctx context.Context, t *testing.T, clientID, code, verifier, redirectURI string) (int, string) {
		t.Helper()

		form := url.Values{}
		form.Set("grant_type", "authorization_code")
		form.Set("client_id", clientID)
		form.Set("code", code)
		form.Set("redirect_uri", redirectURI)
		form.Set("code_verifier", verifier)
		return postTokenRequest(ctx, t, client, form)
	}

	for name, host := range map[string]string{
		"IPv4":      "127.0.0.1",
		"IPv6":      "[::1]",
		"Localhost": "localhost",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			clientID, presented, code, verifier := authorize(ctx, t, host)
			status, body := exchange(ctx, t, clientID, code, verifier, presented)
			requireTokenResponse(t, status, body)
		})
	}

	// RFC 6749 §4.1.3: the redirect_uri at the exchange must be identical to
	// the one the code was issued to. The loopback exception does not apply
	// here, and a refused exchange does not consume the code.
	t.Run("ExchangeFromAnotherPortIsRefused", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		clientID, presented, code, verifier := authorize(ctx, t, "127.0.0.1")

		status, body := exchange(ctx, t, clientID, code, verifier, "http://127.0.0.1:53220/callback")
		requireTokenGrantError(t, status, body)

		status, body = exchange(ctx, t, clientID, code, verifier, presented)
		requireTokenResponse(t, status, body)
	})
}

// RFC 6749 §3.1.2.3: the presented redirect_uri must match one of the
// registered URIs, not only the first. Cursor registers a desktop deep link
// and a web callback and presents the second.
func TestOAuth2AuthorizeAnyRegisteredRedirectURI(t *testing.T) {
	t.Parallel()

	client := coderdtest.New(t, nil)
	_ = coderdtest.CreateFirstUser(t, client)
	oauth2providertest.EnableDCR(t, client)
	ctx := testutil.Context(t, testutil.WaitLong)

	const (
		first  = "cursor://anysphere.cursor-mcp/oauth/callback"
		second = "https://www.cursor.com/agents/mcp/oauth/callback"
	)
	app := oauth2providertest.RegisterPublicClientWithRedirectURIs(t, client, "cursor", first, second)

	verifier, challenge := oauth2providertest.GeneratePKCE(t)
	query := authorizeQuery(t, app.ClientID, "")
	query.Set("code_challenge", challenge)
	query.Set("redirect_uri", second)

	get := sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
	defer get.Body.Close()
	require.Equal(t, http.StatusOK, get.StatusCode, readBody(t, get))

	post := sendAuthorizeRequest(ctx, t, client, http.MethodPost, query)
	defer post.Body.Close()
	require.Equal(t, http.StatusFound, post.StatusCode, readBody(t, post))
	location, err := url.Parse(post.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, second, location.Scheme+"://"+location.Host+location.Path,
		"the code must go to the entry that matched")
	code := location.Query().Get("code")
	require.NotEmpty(t, code, "authorization did not issue a code")

	exchange := func(redirectURI string) (int, string) {
		form := url.Values{}
		form.Set("grant_type", "authorization_code")
		form.Set("client_id", app.ClientID)
		form.Set("code", code)
		form.Set("redirect_uri", redirectURI)
		form.Set("code_verifier", verifier)
		return postTokenRequest(ctx, t, client, form)
	}

	// RFC 6749 §4.1.3: the exchange is bound to the entry the code was issued
	// to, even though the other entry is also registered.
	status, body := exchange(first)
	requireTokenGrantError(t, status, body)

	status, body = exchange(second)
	requireTokenResponse(t, status, body)

	// An unregistered URI is still refused on Coder, with no redirect.
	query.Set("redirect_uri", "https://not-registered.example/callback")
	resp := sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
	defer resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Empty(t, resp.Header.Get("Location"))
	require.Contains(t, readBody(t, resp), "must match one of")
}

func TestOAuth2AuthorizeFollowsCallbackEdit(t *testing.T) {
	t.Parallel()

	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{Database: db, Pubsub: pubsub})
	_ = coderdtest.CreateFirstUser(t, client)
	oauth2providertest.EnableDCR(t, client)
	ctx := testutil.Context(t, testutil.WaitLong)

	const (
		first  = "https://a.example.com/callback"
		second = "https://b.example.com/callback"
		third  = "https://c.example.com/callback"
	)
	app := oauth2providertest.RegisterPublicClientWithRedirectURIs(t, client, "callback-edit", first, second)
	appID, err := uuid.Parse(app.ClientID)
	require.NoError(t, err)

	// Issue a code to the first URI before the edit.
	verifier, challenge := oauth2providertest.GeneratePKCE(t)
	query := authorizeQuery(t, app.ClientID, "")
	query.Set("code_challenge", challenge)
	query.Set("redirect_uri", first)
	post := sendAuthorizeRequest(ctx, t, client, http.MethodPost, query)
	defer post.Body.Close()
	require.Equal(t, http.StatusFound, post.StatusCode, readBody(t, post))
	location, err := url.Parse(post.Header.Get("Location"))
	require.NoError(t, err)
	staleCode := location.Query().Get("code")
	require.NotEmpty(t, staleCode)

	//nolint:gocritic // OAuth2 app management requires owner permission.
	_, err = client.PutOAuth2ProviderApp(ctx, appID, codersdk.PutOAuth2ProviderAppRequest{
		Name:        "callback-edit",
		CallbackURL: third,
	})
	require.NoError(t, err)

	// authorize sends a GET for redirectURI and returns the status, the
	// Location header, and the body.
	authorize := func(redirectURI string) (int, string, string) {
		q := authorizeQuery(t, app.ClientID, "")
		q.Set("redirect_uri", redirectURI)
		resp := sendAuthorizeRequest(ctx, t, client, http.MethodGet, q)
		defer resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Location"), readBody(t, resp)
	}

	// The previous primary is no longer registered and is refused on Coder.
	status, redirected, body := authorize(first)
	require.Equal(t, http.StatusBadRequest, status)
	require.Empty(t, redirected)
	require.Contains(t, body, "must match one of")

	// The other registered URI and the new primary both work.
	status, _, body = authorize(second)
	require.Equal(t, http.StatusOK, status, body)
	status, _, body = authorize(third)
	require.Equal(t, http.StatusOK, status, body)

	// An omitted redirect_uri goes to the new primary.
	omitted := authorizeQuery(t, app.ClientID, "")
	post = sendAuthorizeRequest(ctx, t, client, http.MethodPost, omitted)
	defer post.Body.Close()
	require.Equal(t, http.StatusFound, post.StatusCode, readBody(t, post))
	location, err = url.Parse(post.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, third, location.Scheme+"://"+location.Host+location.Path)

	// A code issued to the removed URI cannot be exchanged. The redirect_uri
	// fails registration matching before the code is looked up, so the
	// answer is invalid_request rather than invalid_grant.
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", app.ClientID)
	form.Set("code", staleCode)
	form.Set("redirect_uri", first)
	form.Set("code_verifier", verifier)
	status, body = postTokenRequest(ctx, t, client, form)
	requireTokenError(t, status, body, codersdk.OAuth2ErrorCodeInvalidRequest)
}

// A callback_url that is not in the list is not registered. Such a row can
// only be written by a binary older than migration 000599.
func TestOAuth2AuthorizeIgnoresCallbackColumn(t *testing.T) {
	t.Parallel()

	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{Database: db, Pubsub: pubsub})
	_ = coderdtest.CreateFirstUser(t, client)
	ctx := testutil.Context(t, testutil.WaitLong)

	const (
		stale = "https://stale.example.com/callback"
		first = "https://a.example.com/callback"
	)
	app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{
		CallbackURL:  stale,
		RedirectUris: []string{first},
	})

	query := authorizeQuery(t, app.ID.String(), "")
	query.Set("redirect_uri", stale)
	resp := sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
	defer resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Empty(t, resp.Header.Get("Location"))

	query.Set("redirect_uri", first)
	resp = sendAuthorizeRequest(ctx, t, client, http.MethodGet, query)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, readBody(t, resp))
}

// A whitespace-only allowlist is configured and grants nothing. It must read
// back as non-empty from every write origin, since empty means unrestricted,
// and authorization must fail closed on it.
func TestOAuth2AuthorizeWhitespaceOnlyAllowlist(t *testing.T) {
	t.Parallel()

	const whitespaceOnly = "   "

	client := coderdtest.New(t, nil)
	_ = coderdtest.CreateFirstUser(t, client)
	oauth2providertest.EnableDCR(t, client)
	ctx := testutil.Context(t, testutil.WaitLong)

	//nolint:gocritic // OAuth2 app management requires owner permission.
	created, err := client.PostOAuth2ProviderApp(ctx, codersdk.PostOAuth2ProviderAppRequest{
		Name:        "whitespace-allowlist-create",
		CallbackURL: appCallbackURL,
		Scope:       whitespaceOnly,
	})
	require.NoError(t, err)

	//nolint:gocritic // OAuth2 app management requires owner permission.
	updated, err := client.PostOAuth2ProviderApp(ctx, codersdk.PostOAuth2ProviderAppRequest{
		Name:        "whitespace-allowlist-update",
		CallbackURL: appCallbackURL,
		Scope:       scopeInCatalog,
	})
	require.NoError(t, err)
	//nolint:gocritic // OAuth2 app management requires owner permission.
	updated, err = client.PutOAuth2ProviderApp(ctx, updated.ID, codersdk.PutOAuth2ProviderAppRequest{
		Name:        updated.Name,
		CallbackURL: updated.CallbackURL,
		Scope:       ptr.Ref(whitespaceOnly),
	})
	require.NoError(t, err)

	// Registration refuses a list that could never authorize.
	_, err = client.PostOAuth2ClientRegistration(ctx, codersdk.OAuth2ClientRegistrationRequest{
		RedirectURIs: []string{appCallbackURL},
		ClientName:   testutil.GetRandomName(t),
		Scope:        whitespaceOnly,
	})
	require.ErrorContains(t, err, "invalid_client_metadata")
	require.ErrorContains(t, err, "scope is blank")

	apps := map[string]codersdk.OAuth2ProviderApp{
		"AdminCreate": created,
		"AdminUpdate": updated,
	}
	for name, app := range apps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			require.NotEmpty(t, app.Scope, "a configured allowlist must not read back as unrestricted")
			require.Empty(t, strings.TrimSpace(app.Scope), "a whitespace-only allowlist names nothing")

			//nolint:gocritic // OAuth2 app management requires owner permission.
			got, err := client.OAuth2ProviderApp(ctx, app.ID)
			require.NoError(t, err)
			require.Equal(t, app.Scope, got.Scope)

			resp := authorizeRequest(ctx, t, client, http.MethodPost, app.ID.String(), "")
			defer resp.Body.Close()
			requireInvalidScope(t, resp, reasonNoGrantableScope)
		})
	}
}
