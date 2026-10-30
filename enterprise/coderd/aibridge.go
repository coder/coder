package coderd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd"
	agplaibridge "github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/aibridge/budget"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/searchquery"
	"github.com/coder/coder/v2/codersdk"
)

const (
	maxListSessionsLimit     = 1000
	maxListModelsLimit       = 1000
	maxListClientsLimit      = 1000
	defaultListSessionsLimit = 100
	defaultListModelsLimit   = 100
	defaultListClientsLimit  = 100
	// aiBridgeRateLimitWindow is the fixed duration for rate limiting AI Bridge
	// requests. This is hardcoded to keep configuration simple.
	aiBridgeRateLimitWindow              = time.Second
	maxOrganizationGroupsAISpendGroupIDs = 100
	// maxAISpendUserIDs caps the user_ids filter on the AI spend endpoints.
	maxAISpendUserIDs = 100
	// maxAISpendExportPeriod bounds an explicit AI spend export window to at
	// most 31 days, matching the maximum length of the monthly default period.
	maxAISpendExportPeriod = codersdk.MaxAISpendPeriodDays * 24 * time.Hour
	// The per-user spend report lists users, not events, so its pages are small.
	defaultOrganizationAISpendLimit = 10
	maxOrganizationAISpendLimit     = 100
	// aiBridgeSessionNetworkCallsLimit caps the per-session network call list
	// returned with session threads. The header count still reflects the full
	// summary total, so the UI surfaces truncation when a session exceeds this.
	// Sessions past the cap need pagination to see the remainder.
	aiBridgeSessionNetworkCallsLimit = 1000
)

// errInvalidCursor is returned when a pagination cursor does not
// reference a valid resource in the expected scope.
var errInvalidCursor = xerrors.New("invalid pagination cursor")

// This name is raised by a trigger function with USING CONSTRAINT.
// It is not a table CHECK constraint, so dbgen does not emit it in
// check_constraint.go.
const userAIBudgetOverridesMustBeGroupMemberConstraint database.CheckConstraint = "user_ai_budget_overrides_must_be_group_member"

// aibridgeHTTPHandler returns the legacy /api/v2/aibridge route tree.
// Kept for backward compatibility only.
//
// NOTE: new endpoints must be registered on the enterprise API
// handler under /api/v2/ai-gateway, not in this shared route builder.
func aibridgeHTTPHandler(api *API, middlewares ...func(http.Handler) http.Handler) func(r chi.Router) {
	return aiBridgeRoutes(api, agplaibridge.AIBridgeRootPath, middlewares...)
}

// aiGatewayHTTPHandler returns the /api/v2/ai-gateway route tree.
// This shares the same route builder as /aibridge for endpoints that
// existed before the rename.
//
// NOTE: new endpoints must be registered on the enterprise API
// handler under /api/v2/ai-gateway, not in this shared route builder.
func aiGatewayHTTPHandler(api *API, middlewares ...func(http.Handler) http.Handler) func(r chi.Router) {
	return aiBridgeRoutes(api, agplaibridge.AIGatewayRootPath, middlewares...)
}

// aiBridgeRoutes builds the shared route tree for the legacy /aibridge
// and /ai-gateway prefixes. It contains the upstream AI provider
// catch-all handler and the management endpoints that were released
// under /aibridge. The stripPrefix parameter selects which URL prefix
// to strip before forwarding to the in-memory aibridged handler.
func aiBridgeRoutes(api *API, stripPrefix string, middlewares ...func(http.Handler) http.Handler) func(r chi.Router) {
	return func(r chi.Router) {
		r.Use(api.RequireFeatureMW(codersdk.FeatureAIBridge))
		r.Group(func(r chi.Router) {
			r.Use(middlewares...)
			r.Get("/sessions", api.aiBridgeListSessions)
			r.Get("/sessions/{session_id}", api.aiBridgeGetSessionThreads)
			r.Get("/models", api.aiBridgeListModels)
			r.Get("/clients", api.aiBridgeListClients)
		})

		// Apply the shared per-request data-plane middleware (per-replica
		// overload protection plus BYOK gating) to the aibridged handler.
		r.Group(func(r chi.Router) {
			r.Use(AIGatewayDataPlaneMiddleware(api.DeploymentValues.AI.BridgeConfig))
			// This is a bit funky but since aibridge only exposes a HTTP
			// handler, this is how it has to be.
			r.HandleFunc("/*", func(rw http.ResponseWriter, r *http.Request) {
				handler := api.AGPL.AIGatewayHandler()
				if handler == nil {
					httpapi.Write(r.Context(), rw, http.StatusNotFound, codersdk.Response{
						Message: "aibridged handler not mounted",
					})
					return
				}

				// Strip the prefix and relay to the aibridged handler.
				http.StripPrefix(stripPrefix, handler).ServeHTTP(rw, r)
			})
		})
	}
}

// AIGatewayDataPlaneMiddleware returns the per-request middleware chain that
// guards the AI Gateway data-plane handler. It is the single source of truth
// shared by the embedded route and the standalone gateway.
func AIGatewayDataPlaneMiddleware(cfg codersdk.AIBridgeConfig) func(http.Handler) http.Handler {
	concurrencyLimiter := httpmw.ConcurrencyLimit(cfg.MaxConcurrency.Value(), "AI Gateway")
	rateLimiter := httpmw.RateLimitByAuthToken(int(cfg.RateLimit.Value()), aiBridgeRateLimitWindow)
	byokGuard := aiGatewayBYOKGuard(cfg)
	return func(next http.Handler) http.Handler {
		return concurrencyLimiter(rateLimiter(byokGuard(next)))
	}
}

func aiGatewayBYOKGuard(cfg codersdk.AIBridgeConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if agplaibridge.IsBYOK(r.Header) && !cfg.AllowBYOK.Value() {
				httpapi.Write(r.Context(), rw, http.StatusForbidden, codersdk.Response{
					Message: "Bring Your Own Key (BYOK) mode is not enabled.",
					Detail:  "Contact your administrator to enable it with --ai-gateway-allow-byok.",
				})
				return
			}
			next.ServeHTTP(rw, r)
		})
	}
}

// aiBridgeListSessions returns AI Bridge sessions (aggregated interceptions).
//
// @Summary List AI Gateway sessions
// @Description Returns AI Gateway sessions, most recently active first, where each session groups the interceptions that share the session ID their client sets.
// @Description Returns only the sessions you can read.
// @Description Requires permission to read AI Gateway interceptions, which the Owner and Auditor roles have.
// @Description Requires a Premium license.
// @Description Also available at `GET /api/v2/aibridge/sessions` for backward compatibility.
// @ID list-ai-gateway-sessions
// @Security CoderSessionToken
// @Produce json
// @Tags AI Gateway
// @Param q query string false "Search query in the format `key:value`. Available keys are: initiator, provider, provider_name, model, client, session_id, organization, started_after, started_before."
// @Param limit query int false "Maximum number of sessions to return. The default is `100` and the maximum is `1000`."
// @Param after_session_id query string false "Cursor pagination after session ID (cannot be used with offset)"
// @Param offset query int false "Offset pagination (cannot be used with after_session_id)"
// @Success 200 {object} codersdk.AIBridgeListSessionsResponse
// @Router /api/v2/ai-gateway/sessions [get]
func (api *API) aiBridgeListSessions(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	apiKey := httpmw.APIKey(r)

	page, ok := coderd.ParsePagination(rw, r)
	if !ok {
		return
	}

	afterSessionID := r.URL.Query().Get("after_session_id")
	if afterSessionID != "" && page.Offset != 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Query parameters have invalid values.",
			Detail:  "Cannot use both after_session_id and offset pagination in the same request.",
		})
		return
	}
	if page.Limit == 0 {
		page.Limit = defaultListSessionsLimit
	}
	if page.Limit > maxListSessionsLimit || page.Limit < 1 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid pagination limit value.",
			Detail:  fmt.Sprintf("Pagination limit must be in range (0, %d]", maxListSessionsLimit),
		})
		return
	}

	queryStr := r.URL.Query().Get("q")
	filter, errs := searchquery.AIBridgeSessions(ctx, api.Database, queryStr, page, apiKey.UserID, afterSessionID)
	if len(errs) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid session search query.",
			Validations: errs,
		})
		return
	}

	// Validate the cursor session exists before running the main query.
	if afterSessionID != "" {
		//nolint:exhaustruct // Only need session_id filter and limit.
		cursor, err := api.Database.ListAIBridgeSessions(ctx, database.ListAIBridgeSessionsParams{
			SessionID: afterSessionID,
			Limit:     1,
		})
		if err != nil {
			api.Logger.Error(ctx, "error validating after_session_id cursor", slog.Error(err))
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error validating after_session_id cursor.",
				Detail:  "", // Don't leak database issue to client.
			})
			return
		}
		if len(cursor) == 0 {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Query parameter has invalid value.",
				Detail:  fmt.Sprintf("after_session_id: session %q not found", afterSessionID),
			})
			return
		}
	}

	var (
		count int64
		rows  []database.ListAIBridgeSessionsRow
	)
	err := api.Database.InTx(func(db database.Store) error {
		var err error
		count, err = db.CountAIBridgeSessions(ctx, database.CountAIBridgeSessionsParams{
			StartedAfter:   filter.StartedAfter,
			StartedBefore:  filter.StartedBefore,
			InitiatorID:    filter.InitiatorID,
			Provider:       filter.Provider,
			ProviderName:   filter.ProviderName,
			Model:          filter.Model,
			Client:         filter.Client,
			SessionID:      filter.SessionID,
			OrganizationID: filter.OrganizationID,
		})
		if err != nil {
			return xerrors.Errorf("count authorized aibridge sessions: %w", err)
		}

		rows, err = db.ListAIBridgeSessions(ctx, filter)
		if err != nil {
			return xerrors.Errorf("list aibridge sessions: %w", err)
		}

		return nil
	}, &database.TxOptions{
		Isolation:    sql.LevelRepeatableRead, // Consistency across queries tables while writes may be occurring.
		ReadOnly:     true,
		TxIdentifier: "aibridge_list_sessions",
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error getting AI Gateway sessions.",
			Detail:  err.Error(),
		})
		return
	}

	sessions := make([]codersdk.AIBridgeSession, len(rows))
	for i, row := range rows {
		sessions[i] = db2sdk.AIBridgeSession(row)
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.AIBridgeListSessionsResponse{
		Count:    count,
		Sessions: sessions,
	})
}

// aiBridgeGetSessionThreads returns a single session with fully expanded
// threads including agentic actions and thinking blocks.
//
// @Summary Get AI Gateway session threads
// @Description Returns one AI Gateway session with a page of its threads, including the agentic actions and model thinking in each thread.
// @Description Returns `404` if the session doesn't exist or you can't read it.
// @Description Requires permission to read AI Gateway interceptions, which the Owner and Auditor roles have.
// @Description Requires a Premium license.
// @Description Also available at `GET /api/v2/aibridge/sessions/{session_id}` for backward compatibility.
// @ID get-ai-gateway-session-threads
// @Security CoderSessionToken
// @Produce json
// @Tags AI Gateway
// @Param session_id path string true "Session ID (client_session_id or interception UUID)"
// @Param after_id query string false "Thread pagination cursor (forward/older)"
// @Param before_id query string false "Thread pagination cursor (backward/newer)"
// @Param limit query int false "Number of threads per page (default 50)"
// @Success 200 {object} codersdk.AIBridgeSessionThreadsResponse
// @Router /api/v2/ai-gateway/sessions/{session_id} [get]
func (api *API) aiBridgeGetSessionThreads(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	sessionIDParam := chi.URLParam(r, "session_id")
	if sessionIDParam == "" {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Missing session_id path parameter.",
		})
		return
	}

	// Parse optional pagination cursors.
	var afterID, beforeID uuid.UUID
	if v := r.URL.Query().Get("after_id"); v != "" {
		var err error
		afterID, err = uuid.Parse(v)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Invalid after_id query parameter.",
				Detail:  err.Error(),
			})
			return
		}
	}
	if v := r.URL.Query().Get("before_id"); v != "" {
		var err error
		beforeID, err = uuid.Parse(v)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Invalid before_id query parameter.",
				Detail:  err.Error(),
			})
			return
		}
	}
	if afterID != uuid.Nil && beforeID != uuid.Nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Cannot use both after_id and before_id in the same request.",
		})
		return
	}

	var limit int32 = 50
	if v := r.URL.Query().Get("limit"); v != "" {
		parsed, err := strconv.ParseInt(v, 10, 32)
		if err != nil || parsed < 1 || parsed > 200 {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Invalid limit query parameter.",
				Detail:  "Limit must be between 1 and 200.",
			})
			return
		}
		limit = int32(parsed)
	}

	// Fetch session metadata by reusing the sessions list query
	// with a session_id filter.
	//nolint:exhaustruct // Let's keep things concise.
	sessions, err := api.Database.ListAIBridgeSessions(ctx, database.ListAIBridgeSessionsParams{
		Limit:     1,
		SessionID: sessionIDParam,
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching session.",
			Detail:  err.Error(),
		})
		return
	}
	if len(sessions) == 0 {
		httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
			Message: "Session not found.",
		})
		return
	}
	session := sessions[0]

	// Fetch paginated session threads and their sub-resources inside
	// a repeatable-read transaction so the data is consistent.
	var (
		allRows       []database.ListAIBridgeSessionThreadsRow
		threadRows    []database.ListAIBridgeSessionThreadsRow
		tokenUsages   []database.AIBridgeTokenUsage
		toolUsages    []database.AIBridgeToolUsage
		userPrompts   []database.AIBridgeUserPrompt
		modelThoughts []database.AIBridgeModelThought
		topDomains    []database.GetAIBridgeSessionTopDomainsRow
		networkCalls  []database.BoundaryLog
	)
	err = api.Database.InTx(func(db database.Store) error {
		// Validate cursor IDs before querying threads. The SQL
		// subquery returns NULL for unknown cursors, which silently
		// filters out all rows instead of surfacing an error.
		if err := validateInterceptionCursor(ctx, db, afterID, "after_id", sessionIDParam); err != nil {
			return err
		}
		if err := validateInterceptionCursor(ctx, db, beforeID, "before_id", sessionIDParam); err != nil {
			return err
		}

		var err error

		// Fetch all interceptions (unpaginated) so we can aggregate
		// session-level token metadata across every thread.
		allRows, err = db.ListAIBridgeSessionThreads(ctx, database.ListAIBridgeSessionThreadsParams{
			SessionID: sessionIDParam,
			AfterID:   uuid.Nil,
			BeforeID:  uuid.Nil,
			// A limit of 0 returns every thread in the session.
			Limit: 0,
		})
		if err != nil {
			return xerrors.Errorf("list all session threads: %w", err)
		}

		threadRows, err = db.ListAIBridgeSessionThreads(ctx, database.ListAIBridgeSessionThreadsParams{
			SessionID: sessionIDParam,
			AfterID:   afterID,
			BeforeID:  beforeID,
			Limit:     limit,
		})
		if err != nil {
			return xerrors.Errorf("list session threads: %w", err)
		}

		// Use all interception IDs for token usage (session-level
		// metadata aggregation needs every thread). Use only the
		// page's IDs for other sub-resources.
		allIDs := make([]uuid.UUID, len(allRows))
		for i, row := range allRows {
			allIDs[i] = row.AIBridgeInterception.ID
		}
		ids := make([]uuid.UUID, len(threadRows))
		for i, row := range threadRows {
			ids[i] = row.AIBridgeInterception.ID
		}

		tokenUsages, err = db.ListAIBridgeTokenUsagesByInterceptionIDs(ctx, allIDs)
		if err != nil {
			return xerrors.Errorf("list token usages: %w", err)
		}

		toolUsages, err = db.ListAIBridgeToolUsagesByInterceptionIDs(ctx, ids)
		if err != nil {
			return xerrors.Errorf("list tool usages: %w", err)
		}

		userPrompts, err = db.ListAIBridgeUserPromptsByInterceptionIDs(ctx, ids)
		if err != nil {
			return xerrors.Errorf("list user prompts: %w", err)
		}

		modelThoughts, err = db.ListAIBridgeModelThoughtsByInterceptionIDs(ctx, ids)
		if err != nil {
			return xerrors.Errorf("list model thoughts: %w", err)
		}

		// Aggregate the session's top network destination. Scoped by session
		// ID (not the page) so the summary reflects the whole session. The
		// summary card renders only the single most-contacted domain plus a
		// "+N more" count derived from NetworkDomainCount, so we fetch one row.
		topDomains, err = db.GetAIBridgeSessionTopDomains(ctx, database.GetAIBridgeSessionTopDomainsParams{
			SessionID: sessionIDParam,
			Limit:     1,
		})
		if err != nil {
			return xerrors.Errorf("get session top domains: %w", err)
		}

		// List the session's individual network calls. Scoped by session ID
		// (not the page) so the list reflects the whole session, consistent
		// with the network call summary.
		networkCalls, err = db.ListAIBridgeSessionNetworkCalls(ctx, database.ListAIBridgeSessionNetworkCallsParams{
			SessionID: sessionIDParam,
			Limit:     aiBridgeSessionNetworkCallsLimit,
		})
		if err != nil {
			return xerrors.Errorf("list session network calls: %w", err)
		}

		return nil
	}, &database.TxOptions{
		Isolation:    sql.LevelRepeatableRead,
		ReadOnly:     true,
		TxIdentifier: "aibridge_get_session_threads",
	})
	if err != nil {
		if errors.Is(err, errInvalidCursor) {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Invalid pagination cursor.",
				Detail:  err.Error(),
			})
			return
		}
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching session threads.",
			Detail:  err.Error(),
		})
		return
	}

	resp := db2sdk.AIBridgeSessionThreads(db2sdk.AIBridgeSessionThreadsParams{
		Session:       session,
		Interceptions: threadRows,
		TokenUsages:   tokenUsages,
		ToolUsages:    toolUsages,
		UserPrompts:   userPrompts,
		ModelThoughts: modelThoughts,
		TopDomains:    topDomains,
		NetworkCalls:  networkCalls,
	})

	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// likePatternEscaper makes a string match itself under a Postgres LIKE
// pattern, which uses backslash as its default escape character.
var likePatternEscaper = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// aiBridgeListModels returns all AI Bridge models a user can see.
//
// @Summary List AI Gateway models
// @Description Returns the models recorded in the completed AI Gateway interceptions you can read, in alphabetical order.
// @Description Requires permission to read AI Gateway interceptions, which the Owner and Auditor roles have.
// @Description Requires a Premium license.
// @Description Also available at `GET /api/v2/aibridge/models` for backward compatibility.
// @ID list-ai-gateway-models
// @Security CoderSessionToken
// @Produce json
// @Tags AI Gateway
// @Param q query string false "Search query in the format `key:value`. Available keys are: model. A bare term searches by model. The match is a case-insensitive substring."
// @Param model query string false "Literal model identifier substring, matched case-insensitively. Cannot be combined with q."
// @Success 200 {array} string
// @Router /api/v2/ai-gateway/models [get]
func (api *API) aiBridgeListModels(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	page, ok := coderd.ParsePagination(rw, r)
	if !ok {
		return
	}

	if page.Limit == 0 {
		page.Limit = defaultListModelsLimit
	}

	if page.Limit > maxListModelsLimit || page.Limit < 1 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid pagination limit value.",
			Detail:  fmt.Sprintf("Pagination limit must be in range (0, %d]", maxListModelsLimit),
		})
		return
	}

	queryStr := r.URL.Query().Get("q")
	modelSubstring := r.URL.Query().Get("model")
	if queryStr != "" && modelSubstring != "" {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Query parameters \"q\" and \"model\" cannot be combined.",
		})
		return
	}

	filter, errs := searchquery.AIBridgeModels(queryStr, page)
	if len(errs) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid AI Gateway models search query.",
			Validations: errs,
		})
		return
	}
	// The search grammar cannot carry every recorded identifier (quotes end a
	// quoted value) and the query matches with LIKE, so the explicit parameter
	// escapes the pattern characters to match the identifier literally.
	if modelSubstring != "" {
		filter.Model = likePatternEscaper.Replace(modelSubstring)
	}

	models, err := api.Database.ListAIBridgeModels(ctx, filter)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error getting AI Gateway models.",
			Detail:  err.Error(),
		})
		return
	}
	// An empty result must encode as [], not null.
	if models == nil {
		models = []string{}
	}

	httpapi.Write(ctx, rw, http.StatusOK, models)
}

// aiBridgeListClients returns all AI Bridge clients a user can see.
//
// @Summary List AI Gateway clients
// @Description Returns the clients recorded in the completed AI Gateway interceptions you can read, in alphabetical order, with `Unknown` for interceptions that have no client.
// @Description Requires permission to read AI Gateway interceptions, which the Owner and Auditor roles have.
// @Description Requires a Premium license.
// @Description Also available at `GET /api/v2/aibridge/clients` for backward compatibility.
// @ID list-ai-gateway-clients
// @Security CoderSessionToken
// @Produce json
// @Tags AI Gateway
// @Success 200 {array} string
// @Router /api/v2/ai-gateway/clients [get]
func (api *API) aiBridgeListClients(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	page, ok := coderd.ParsePagination(rw, r)
	if !ok {
		return
	}

	if page.Limit == 0 {
		page.Limit = defaultListClientsLimit
	}

	if page.Limit > maxListClientsLimit || page.Limit < 1 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid pagination limit value.",
			Detail:  fmt.Sprintf("Pagination limit must be in range (0, %d]", maxListClientsLimit),
		})
		return
	}

	queryStr := r.URL.Query().Get("q")
	filter, errs := searchquery.AIBridgeClients(queryStr, page)

	if len(errs) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid AI Gateway clients search query.",
			Validations: errs,
		})
		return
	}

	clients, err := api.Database.ListAIBridgeClients(ctx, filter)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error getting AI Gateway clients.",
			Detail:  err.Error(),
		})
		return
	}
	// An empty result must encode as [], not null.
	if clients == nil {
		clients = []string{}
	}

	httpapi.Write(ctx, rw, http.StatusOK, clients)
}

// aiGatewayRetention returns the AI Gateway data retention. It holds no usage
// data, so any authenticated user can read it when the AI Gateway feature is
// enabled, without access to the deployment config.
//
// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Get AI Gateway data retention
// @ID get-ai-gateway-data-retention
// @Security CoderSessionToken
// @Produce json
// @Tags AI Gateway
// @Success 200 {object} codersdk.AIGatewayRetention
// @Router /api/experimental/ai-gateway/retention [get]
// @x-apidocgen {"skip": true}
func (api *API) aiGatewayRetention(rw http.ResponseWriter, r *http.Request) {
	retention := api.DeploymentValues.AI.BridgeConfig.Retention.Value()
	httpapi.Write(r.Context(), rw, http.StatusOK, codersdk.AIGatewayRetention{
		// A retention of zero or less disables purging.
		RetentionMillis: max(retention.Milliseconds(), 0),
	})
}

// validateInterceptionCursor checks that a pagination cursor refers to an
// existing interception. When sessionID is non-empty the interception must
// also belong to that session. Returns errInvalidCursor on failure so
// callers can distinguish bad cursors from internal errors.
func validateInterceptionCursor(ctx context.Context, db database.Store, cursorID uuid.UUID, cursorName, sessionID string) error {
	if cursorID == uuid.Nil {
		return nil
	}
	interception, err := db.GetAIBridgeInterceptionByID(ctx, cursorID)
	if err != nil {
		return xerrors.Errorf("%s: interception %s not found: %w", cursorName, cursorID, errInvalidCursor)
	}
	if sessionID != "" && interception.SessionID != sessionID {
		return xerrors.Errorf("%s: interception %s does not belong to session %s: %w", cursorName, cursorID, sessionID, errInvalidCursor)
	}
	return nil
}

// @Summary Get group AI budget
// @Description Returns the AI budget of a group, which is the spend limit that applies to each of its members.
// @Description Returns `404` if the group has no budget.
// @Description Requires permission to read the group, which members have for their own groups and the Owner, Auditor, Template Admin, User Admin, Organization Admin, Organization Auditor, Organization User Admin, and Organization Template Admin roles have for the groups in their scope.
// @Description Requires a Premium license.
// @ID get-group-ai-budget
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param group path string true "Group ID" format(uuid)
// @Success 200 {object} codersdk.GroupAIBudget
// @Router /api/v2/groups/{group}/ai/budget [get]
func (api *API) groupAIBudget(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	group := httpmw.GroupParam(r)

	groupBudget, err := api.Database.GetGroupAIBudget(ctx, group.ID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "get group AI budget", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, db2sdk.GroupAIBudget(groupBudget))
}

// validAISpendLimit reports whether the limit is within the configurable
// maximum, writing a 400 when it is not.
func validAISpendLimit(ctx context.Context, rw http.ResponseWriter, spendLimitMicros int64) bool {
	if spendLimitMicros <= codersdk.MaxAISpendLimitMicros {
		return true
	}
	httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
		Message: "Invalid AI spend limit.",
		Validations: []codersdk.ValidationError{{
			Field:  "spend_limit_micros",
			Detail: fmt.Sprintf("Must not exceed %d.", codersdk.MaxAISpendLimitMicros),
		}},
	})
	return false
}

// @Summary Upsert group AI budget
// @Description Creates or replaces the AI budget of a group, which is the spend limit that applies to each of its members.
// @Description Requires permission to update the group, which the Owner, User Admin, Organization Admin, and Organization User Admin roles have.
// @Description Requires a Premium license.
// @ID upsert-group-ai-budget
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Enterprise
// @Param group path string true "Group ID" format(uuid)
// @Param request body codersdk.UpsertGroupAIBudgetRequest true "AI budget for the group. `spend_limit_micros` is the limit per member for each budget period, in millionths of a dollar, from `0` to `1000000000000`."
// @Success 200 {object} codersdk.GroupAIBudget
// @Router /api/v2/groups/{group}/ai/budget [put]
func (api *API) upsertGroupAIBudget(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		group             = httpmw.GroupParam(r)
		auditor           = api.AGPL.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.AuditableGroupAIBudget](rw, &audit.RequestParams{
			Audit:          *auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: group.OrganizationID,
		})
	)
	defer commitAudit()

	var req codersdk.UpsertGroupAIBudgetRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if !validAISpendLimit(ctx, rw, req.SpendLimitMicros) {
		return
	}

	// Capture the existing budget (if any) so the audit log records the
	// before-state. An absent row leaves aReq.Old as the zero value.
	oldBudget, err := api.Database.GetGroupAIBudget(ctx, group.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		api.Logger.Error(ctx, "fetch existing group AI budget for audit", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	aReq.Old = oldBudget.Auditable(group.Name)

	newBudget, err := api.Database.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
		GroupID:          group.ID,
		SpendLimitMicros: req.SpendLimitMicros,
	})
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "upsert group AI budget", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	aReq.New = newBudget.Auditable(group.Name)

	httpapi.Write(ctx, rw, http.StatusOK, db2sdk.GroupAIBudget(newBudget))
}

// @Summary Delete group AI budget
// @Description Deletes the AI budget of a group, so the group no longer sets a spend limit for its members.
// @Description Returns `404` if the group has no budget.
// @Description Requires permission to update the group, which the Owner, User Admin, Organization Admin, and Organization User Admin roles have.
// @Description Requires a Premium license.
// @ID delete-group-ai-budget
// @Security CoderSessionToken
// @Tags Enterprise
// @Param group path string true "Group ID" format(uuid)
// @Success 204
// @Router /api/v2/groups/{group}/ai/budget [delete]
func (api *API) deleteGroupAIBudget(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		group             = httpmw.GroupParam(r)
		auditor           = api.AGPL.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.AuditableGroupAIBudget](rw, &audit.RequestParams{
			Audit:          *auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionDelete,
			OrganizationID: group.OrganizationID,
		})
	)
	defer commitAudit()

	deleted, err := api.Database.DeleteGroupAIBudget(ctx, group.ID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "delete group AI budget", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	aReq.Old = deleted.Auditable(group.Name)

	rw.WriteHeader(http.StatusNoContent)
}

// @Summary Get user AI budget override
// @Description Returns the AI budget override of a user, which replaces the budgets of their groups.
// @Description Returns `404` if the user has no override.
// @Description Requires permission to read the user, which you have for yourself and which the Owner, Auditor, Template Admin, User Admin, Organization Admin, and Organization User Admin roles have for all users.
// @Description Requires a Premium license.
// @ID get-user-ai-budget-override
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.UserAIBudgetOverride
// @Router /api/v2/users/{user}/ai/budget/override [get]
func (api *API) userAIBudgetOverride(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := httpmw.UserParam(r)

	override, err := api.Database.GetUserAIBudgetOverride(ctx, user.ID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "get user AI budget override", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, db2sdk.UserAIBudgetOverride(override))
}

// @Summary Upsert user AI budget override
// @Description Creates or replaces the AI budget override of a user, which sets their spend limit instead of the budgets of their groups and attributes their spend to the group in `group_id`.
// @Description The user must be a member of that group, and you can't set an override for a system user.
// @Description Requires permission to update both the user and the group, which the Owner and User Admin roles have.
// @Description Requires a Premium license.
// @ID upsert-user-ai-budget-override
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Enterprise
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param request body codersdk.UpsertUserAIBudgetOverrideRequest true "AI budget override for the user. `group_id` is the group that the user's spend is attributed to. `spend_limit_micros` is the user's limit for each budget period, in millionths of a dollar, from `0` to `1000000000000`."
// @Success 200 {object} codersdk.UserAIBudgetOverride
// @Router /api/v2/users/{user}/ai/budget/override [put]
func (api *API) upsertUserAIBudgetOverride(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := httpmw.UserParam(r)
	if user.IsSystem {
		api.Logger.Warn(ctx, "disallowed setting AI budget override for system user", slog.F("user_id", user.ID))
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "Forbidden",
			Detail:  "Cannot set an AI budget override for a system user.",
		})
		return
	}

	var req codersdk.UpsertUserAIBudgetOverrideRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if !validAISpendLimit(ctx, rw, req.SpendLimitMicros) {
		return
	}

	// Look up the new group first so a missing or forbidden group_id
	// returns 404. We also need the group for the audit log.
	newGroup, err := api.Database.GetGroupByID(ctx, req.GroupID)
	if err != nil {
		if httpapi.Is404Error(err) {
			httpapi.ResourceNotFound(rw)
			return
		}
		api.Logger.Error(ctx, "get group for user AI budget override", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	auditor := api.AGPL.Auditor.Load()
	aReq, commitAudit := audit.InitRequest[database.AuditableUserAIBudgetOverride](rw, &audit.RequestParams{
		Audit:          *auditor,
		Log:            api.Logger,
		Request:        r,
		Action:         database.AuditActionWrite,
		OrganizationID: newGroup.OrganizationID,
	})
	defer commitAudit()

	// Capture the existing override (if any) so the audit log records the
	// before-state. An absent row leaves aReq.Old as the zero value.
	oldOverride, overrideErr := api.Database.GetUserAIBudgetOverride(ctx, user.ID)
	if overrideErr != nil && !errors.Is(overrideErr, sql.ErrNoRows) {
		api.Logger.Error(ctx, "fetch existing user AI budget override for audit", slog.Error(overrideErr))
		httpapi.InternalServerError(rw, overrideErr)
		return
	}
	var oldGroupName string
	if overrideErr == nil {
		// This lookup exists only to record the old group's name in the audit
		// diff. Use a system context so it does not add a read requirement on
		// the old group that the upsert itself does not impose.
		oldGroup, groupErr := api.Database.GetGroupByID(dbauthz.AsSystemRestricted(ctx), oldOverride.GroupID) //nolint:gocritic // see above
		if groupErr != nil {
			api.Logger.Error(ctx, "fetch old group for user AI budget override audit", slog.Error(groupErr))
			httpapi.InternalServerError(rw, groupErr)
			return
		}
		oldGroupName = oldGroup.Name
	}
	aReq.Old = oldOverride.Auditable(user.Username, oldGroupName)

	override, err := api.Database.UpsertUserAIBudgetOverride(ctx, database.UpsertUserAIBudgetOverrideParams{
		UserID:           user.ID,
		GroupID:          req.GroupID,
		SpendLimitMicros: req.SpendLimitMicros,
	})
	// A trigger enforces that the user must be a member of the attributed
	// group; it raises check_violation with this constraint name. Map
	// the violation to a structured 400.
	if database.IsCheckViolation(err, userAIBudgetOverridesMustBeGroupMemberConstraint) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "User is not a member of the referenced group.",
			Validations: []codersdk.ValidationError{{
				Field:  "group_id",
				Detail: "user must be a member of this group",
			}},
		})
		return
	}
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "upsert user AI budget override", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	aReq.New = override.Auditable(user.Username, newGroup.Name)

	httpapi.Write(ctx, rw, http.StatusOK, db2sdk.UserAIBudgetOverride(override))
}

// @Summary Delete user AI budget override
// @Description Deletes the AI budget override of a user, which returns them to the budget of their effective group.
// @Description Returns `404` if the user has no override.
// @Description Requires permission to update both the user and the group the override attributes spend to, which the Owner and User Admin roles have.
// @Description Requires a Premium license.
// @ID delete-user-ai-budget-override
// @Security CoderSessionToken
// @Tags Enterprise
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 204
// @Router /api/v2/users/{user}/ai/budget/override [delete]
func (api *API) deleteUserAIBudgetOverride(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := httpmw.UserParam(r)

	// Fetch the existing override first for audit purposes.
	userOverride, err := api.Database.GetUserAIBudgetOverride(ctx, user.ID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "fetch user AI budget override for delete", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	group, err := api.Database.GetGroupByID(ctx, userOverride.GroupID)
	if err != nil {
		api.Logger.Error(ctx, "get group for user AI budget override delete audit", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	auditor := api.AGPL.Auditor.Load()
	aReq, commitAudit := audit.InitRequest[database.AuditableUserAIBudgetOverride](rw, &audit.RequestParams{
		Audit:          *auditor,
		Log:            api.Logger,
		Request:        r,
		Action:         database.AuditActionDelete,
		OrganizationID: group.OrganizationID,
	})
	defer commitAudit()

	_, err = api.Database.DeleteUserAIBudgetOverride(ctx, user.ID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "delete user AI budget override", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	// Populate the audit snapshot only after delete succeeds. Setting
	// it earlier would record a phantom entry if delete races a
	// concurrent delete and returns 404.
	aReq.Old = userOverride.Auditable(user.Username, group.Name)

	rw.WriteHeader(http.StatusNoContent)
}

// currentAIBudgetWindow returns the current AI budget period window based on
// the configured budget period.
func (api *API) currentAIBudgetWindow() (budget.PeriodWindow, error) {
	period := codersdk.NewAIBudgetPeriodFromString(api.DeploymentValues.AI.BridgeConfig.BudgetPeriod)
	return budget.CurrentPeriod(api.Clock.Now(), period)
}

// @Summary Get user AI spend
// @Description Returns the user's site-wide effective AI budget and spend in the current budget period.
// @Description The effective group is resolved across all of the user's organizations, the same way AI Gateway resolves a budget for a request that is not scoped to an organization.
// @Description The response does not depend on which organizations the caller can read.
// @Description To see spend per organization, use GET /users/{user}/ai/spend/organizations.
// @Description Requires permission to read the user, which you have for yourself and which the Owner, Auditor, Template Admin, User Admin, Organization Admin, and Organization User Admin roles have for all users.
// @Description Requires a Premium license.
// @ID get-user-ai-spend
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.UserAISpendStatus
// @Router /api/v2/users/{user}/ai/spend [get]
func (api *API) userAISpendStatus(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := httpmw.UserParam(r)
	logger := api.Logger.With(slog.F("user_id", user.ID))

	periodWindow, err := api.currentAIBudgetWindow()
	if err != nil {
		logger.Error(ctx, "failed to compute AI budget period", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	logger = logger.With(
		slog.F("period_start", periodWindow.Start),
		slog.F("period_end", periodWindow.End),
	)

	budgetPolicy := codersdk.NewAIBudgetPolicyFromString(api.DeploymentValues.AI.BridgeConfig.BudgetPolicy)
	effectiveGroup, ok, err := budget.ResolveUserEffectiveGroup(ctx, api.Database, user.ID, uuid.NullUUID{}, budgetPolicy)
	if err != nil {
		logger.Error(ctx, "failed to resolve user AI budget", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	resp := codersdk.UserAISpendStatus{
		UserAIBudgetSummary: codersdk.UserAIBudgetSummary{
			UserID: user.ID,
		},
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{
			PeriodStart: periodWindow.Start,
			PeriodEnd:   periodWindow.End,
		},
	}

	if ok {
		resp.EffectiveGroupID = &effectiveGroup.GroupID
		resp.EffectiveBudget = aiBudgetLimitToSDK(effectiveGroup.Limit)
		logger = logger.With(slog.F("effective_group_id", effectiveGroup.GroupID))

		spend, err := api.Database.GetUserAISpendSince(ctx, database.GetUserAISpendSinceParams{
			UserID:           user.ID,
			EffectiveGroupID: effectiveGroup.GroupID,
			PeriodStart:      periodWindow.Start,
		})
		if err != nil {
			logger.Error(ctx, "failed to get user AI spend", slog.Error(err))
			httpapi.InternalServerError(rw, err)
			return
		}
		resp.CurrentSpendMicros = spend.SpendMicros
	}

	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// @Summary Get user AI spend by organization
// @Description Returns the user's effective AI budget and current-period spend in each organization that the user is a current member of and that the caller can read.
// @Description Organizations the caller cannot read are omitted, so the response for a given user can differ between callers.
// @Description Each organization's effective group is resolved the same way AI Gateway resolves a budget for a request in that organization, falling back to the organization's Everyone group.
// @Description organization_id is the organization of the user's site-wide effective group, as reported by GET /users/{user}/ai/spend, and is null when that organization is not in organizations.
// @Description Access requires permission to read the user, as for GET /users/{user}/ai/spend.
// @ID get-user-ai-spend-by-organization
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param user path string true "User ID, username, or me"
// @Success 200 {object} codersdk.UserOrganizationsAISpendStatus
// @Router /api/v2/users/{user}/ai/spend/organizations [get]
func (api *API) userOrganizationsAISpendStatus(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := httpmw.UserParam(r)
	logger := api.Logger.With(slog.F("user_id", user.ID))

	periodWindow, err := api.currentAIBudgetWindow()
	if err != nil {
		logger.Error(ctx, "failed to compute AI budget period", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	logger = logger.With(
		slog.F("period_start", periodWindow.Start),
		slog.F("period_end", periodWindow.End),
	)

	budgetPolicy := codersdk.NewAIBudgetPolicyFromString(api.DeploymentValues.AI.BridgeConfig.BudgetPolicy)
	organizations, err := api.userOrganizationsAISpend(ctx, user.ID, periodWindow.Start, budgetPolicy)
	if err != nil {
		logger.Error(ctx, "failed to get user AI spend per organization", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	resp := codersdk.UserOrganizationsAISpendStatus{
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{
			PeriodStart: periodWindow.Start,
			PeriodEnd:   periodWindow.End,
		},
		Organizations: organizations,
	}

	// The site-wide group tells the client which organization to show first.
	// It can land in an organization the caller cannot read, so report it only
	// when that organization is in the caller-visible list.
	siteWideGroup, ok, err := budget.ResolveUserEffectiveGroup(ctx, api.Database, user.ID, uuid.NullUUID{}, budgetPolicy)
	if err != nil {
		logger.Error(ctx, "failed to resolve user AI budget", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	if ok && slices.ContainsFunc(organizations, func(entry codersdk.UserOrganizationAISpend) bool {
		return entry.Organization.ID == siteWideGroup.OrganizationID
	}) {
		resp.OrganizationID = &siteWideGroup.OrganizationID
	}

	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// userOrganizationsAISpend returns the user's effective group, budget and
// spend since periodStart in each live organization they are a member of,
// ordered by organization name. Organizations where no effective group
// resolves are omitted. The result is never nil.
func (api *API) userOrganizationsAISpend(ctx context.Context, userID uuid.UUID, periodStart time.Time, budgetPolicy codersdk.AIBudgetPolicy) ([]codersdk.UserOrganizationAISpend, error) {
	// The budget and spend queries below only check that the caller can read
	// the user. dbauthz filters this list to organizations the caller can
	// read, which keeps an organization-scoped admin from seeing the budget
	// and spend of the user's other organizations. Spend is only queried for
	// the organizations that remain.
	orgs, err := api.Database.GetOrganizationsByUserID(ctx, database.GetOrganizationsByUserIDParams{
		UserID:  userID,
		Deleted: sql.NullBool{Bool: false, Valid: true},
	})
	if err != nil {
		return nil, xerrors.Errorf("get user organizations: %w", err)
	}
	slices.SortFunc(orgs, func(a, b database.Organization) int {
		return strings.Compare(a.Name, b.Name)
	})

	entries := make([]codersdk.UserOrganizationAISpend, 0, len(orgs))
	groupIDs := make([]uuid.UUID, 0, len(orgs))
	for _, org := range orgs {
		group, ok, err := budget.ResolveUserEffectiveGroup(ctx, api.Database, userID, uuid.NullUUID{UUID: org.ID, Valid: true}, budgetPolicy)
		if err != nil {
			return nil, xerrors.Errorf("resolve effective group in organization %s: %w", org.ID, err)
		}
		if !ok {
			continue
		}
		entries = append(entries, codersdk.UserOrganizationAISpend{
			Organization: db2sdk.Organization(org).MinimalOrganization,
			AISpendBudgetStatus: codersdk.AISpendBudgetStatus{
				EffectiveGroupID: group.GroupID,
				EffectiveBudget:  aiBudgetLimitToSDK(group.Limit),
			},
		})
		groupIDs = append(groupIDs, group.GroupID)
	}

	spends, err := api.Database.GetUserAISpendByEffectiveGroupsSince(ctx, database.GetUserAISpendByEffectiveGroupsSinceParams{
		UserID:            userID,
		EffectiveGroupIds: groupIDs,
		PeriodStart:       periodStart,
	})
	if err != nil {
		return nil, xerrors.Errorf("get user AI spend by effective groups: %w", err)
	}
	spendByGroup := make(map[uuid.UUID]int64, len(spends))
	for _, spend := range spends {
		spendByGroup[spend.EffectiveGroupID] = spend.SpendMicros
	}
	for i := range entries {
		entries[i].CurrentSpendMicros = spendByGroup[entries[i].EffectiveGroupID]
	}
	return entries, nil
}

// aiBudgetLimitToSDK converts a resolved budget limit, returning nil when no
// limit applies.
func aiBudgetLimitToSDK(limit *budget.Limit) *codersdk.AIBudgetLimit {
	if limit == nil {
		return nil
	}
	return &codersdk.AIBudgetLimit{
		SpendLimitMicros: limit.SpendLimitMicros,
		LimitSource:      limit.Source,
	}
}

// @Summary Get organization groups AI spend
// @Description Returns AI spend limits and aggregate spend for the requested groups.
// @Description A maximum of 100 group IDs may be requested per call, and requests with more are rejected, so callers are expected to batch across multiple requests.
// @Description Unknown or unreadable group IDs are silently omitted.
// @ID get-organization-groups-ai-spend
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID, name, or `default` for the default organization." format(uuid)
// @Param group_ids query string true "Comma-separated list of group IDs (maximum 100)"
// @Success 200 {object} codersdk.OrganizationGroupsAISpend
// @Router /api/v2/organizations/{organization}/groups/ai/spend [get]
func (api *API) organizationGroupsAISpend(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	logger := api.Logger.With(slog.F("organization_id", org.ID))

	parser := httpapi.NewQueryParamParser()
	parser.RequiredNotEmpty("group_ids")
	groupIDs := parser.UUIDs(r.URL.Query(), nil, "group_ids")
	parser.ErrorExcessParams(r.URL.Query())
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Query parameters have invalid values.",
			Validations: parser.Errors,
		})
		return
	}
	if len(groupIDs) > maxOrganizationGroupsAISpendGroupIDs {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf(
				"group_ids has %d entries, maximum is %d.",
				len(groupIDs), maxOrganizationGroupsAISpendGroupIDs,
			),
		})
		return
	}

	periodWindow, err := api.currentAIBudgetWindow()
	if err != nil {
		logger.Error(ctx, "failed to compute AI budget period", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	logger = logger.With(
		slog.F("period_start", periodWindow.Start),
		slog.F("period_end", periodWindow.End),
	)

	rows, err := api.Database.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
		OrganizationID: org.ID,
		GroupIds:       groupIDs,
		PeriodStart:    periodWindow.Start,
	})
	if err != nil {
		logger.Error(ctx, "failed to get organization groups AI spend", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	resp := codersdk.OrganizationGroupsAISpend{
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{
			PeriodStart: periodWindow.Start,
			PeriodEnd:   periodWindow.End,
		},
		Groups: make([]codersdk.OrganizationGroupAISpend, 0, len(rows)),
	}
	for _, row := range rows {
		resp.Groups = append(resp.Groups, db2sdk.OrganizationGroupAISpend(row))
	}

	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// @Summary Get organization member AI spend
// @ID get-organization-member-ai-spend
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID or name"
// @Param user path string true "User ID, username, or me"
// @Success 200 {object} codersdk.OrganizationMemberAISpendStatus
// @Router /api/v2/organizations/{organization}/members/{user}/ai/spend [get]
func (api *API) organizationMemberAISpendStatus(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	member := httpmw.OrganizationMemberParam(r)
	logger := api.Logger.With(
		slog.F("organization_id", org.ID),
		slog.F("user_id", member.UserID),
	)

	periodWindow, err := api.currentAIBudgetWindow()
	if err != nil {
		logger.Error(ctx, "failed to compute AI budget period", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	// Resolve within this organization only, matching how AI Gateway
	// attributes a request made in it. The resolver and spend queries
	// authorize reading the user, so a caller who can see the membership
	// but not the user gets a 404, as on the user spend endpoint.
	budgetPolicy := codersdk.NewAIBudgetPolicyFromString(api.DeploymentValues.AI.BridgeConfig.BudgetPolicy)
	effectiveGroup, ok, err := budget.ResolveUserEffectiveGroup(ctx, api.Database, member.UserID, uuid.NullUUID{UUID: org.ID, Valid: true}, budgetPolicy)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		logger.Error(ctx, "failed to resolve user AI budget", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	if !ok {
		// The organization is deleted or no longer has the user as a member.
		httpapi.ResourceNotFound(rw)
		return
	}

	spend, err := api.Database.GetUserAISpendSince(ctx, database.GetUserAISpendSinceParams{
		UserID:           member.UserID,
		EffectiveGroupID: effectiveGroup.GroupID,
		PeriodStart:      periodWindow.Start,
	})
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		logger.Error(ctx, "failed to get user AI spend",
			slog.F("effective_group_id", effectiveGroup.GroupID),
			slog.Error(err),
		)
		httpapi.InternalServerError(rw, err)
		return
	}

	resp := codersdk.OrganizationMemberAISpendStatus{
		OrganizationID: org.ID,
		UserID:         member.UserID,
		AISpendBudgetStatus: codersdk.AISpendBudgetStatus{
			EffectiveGroupID:   effectiveGroup.GroupID,
			EffectiveBudget:    aiBudgetLimitToSDK(effectiveGroup.Limit),
			CurrentSpendMicros: spend.SpendMicros,
		},
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{
			PeriodStart: periodWindow.Start,
			PeriodEnd:   periodWindow.End,
		},
	}

	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// AISpendExportCSVHeader is the CSV column order for the AI spend export.
var AISpendExportCSVHeader = []string{
	"user_id", "username", "group_id", "group_name", "organization_id", "organization_name",
	"model", "provider", "provider_name",
	"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens",
	"cost_micros", "period_start", "period_end", "client",
}

// csvFormulaPrefixes are the leading characters a spreadsheet treats as the
// start of a formula rather than text.
const csvFormulaPrefixes = "=+-@\t\r"

// escapeCSVCell prefixes a leading formula character with a single quote, which
// spreadsheets strip on display, so the value renders as its original text
// instead of being evaluated.
func escapeCSVCell(value string) string {
	if value == "" || !strings.ContainsRune(csvFormulaPrefixes, rune(value[0])) {
		return value
	}
	return "'" + value
}

// aiSpendPeriod is the applied [start, end) report window.
type aiSpendPeriod struct {
	start, end time.Time
}

// aiSpendPeriod resolves the report window from the request, ignoring AI
// Gateway data retention. Use aiSpendRetainedPeriod for raw AI Gateway data,
// which is subject to data retention. It defaults to the current budget
// period. Explicit bounds must be supplied together, are interpreted as UTC
// and span at most 31 days. Unknown parameters are rejected. On invalid input
// it writes the error response and returns ok=false.
func (api *API) aiSpendPeriod(ctx context.Context, rw http.ResponseWriter, r *http.Request, parser *httpapi.QueryParamParser) (period aiSpendPeriod, ok bool) {
	query := r.URL.Query()
	hasStart := query.Has("period_start")
	hasEnd := query.Has("period_end")
	start := parser.Time3339Nano(query, time.Time{}, "period_start")
	end := parser.Time3339Nano(query, time.Time{}, "period_end")
	parser.ErrorExcessParams(query)
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Query parameters have invalid values.",
			Validations: parser.Errors,
		})
		return aiSpendPeriod{}, false
	}

	switch {
	case !hasStart && !hasEnd:
		// No period was requested, so use the budget period.
		window, err := api.currentAIBudgetWindow()
		if err != nil {
			api.Logger.Error(ctx, "failed to compute AI budget period", slog.Error(err))
			httpapi.InternalServerError(rw, err)
			return aiSpendPeriod{}, false
		}
		period.start, period.end = window.Start, window.End
	case hasStart != hasEnd:
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Query parameters \"period_start\" and \"period_end\" must be provided together.",
		})
		return aiSpendPeriod{}, false
	default:
		// The caller asked for this period, so validate it.
		if !start.Before(end) {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Query parameter \"period_start\" must be before \"period_end\".",
			})
			return aiSpendPeriod{}, false
		}
		if end.Sub(start) > maxAISpendExportPeriod {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Query period must not exceed 31 days.",
			})
			return aiSpendPeriod{}, false
		}
		period.start, period.end = start, end
	}
	return period, true
}

// aiSpendRetainedPeriod is aiSpendPeriod limited to the AI Gateway data
// retention window. Use it for raw AI Gateway data, which is subject to data
// retention. It narrows a default period to the window, rejects an explicit
// period that starts before it.
func (api *API) aiSpendRetainedPeriod(ctx context.Context, rw http.ResponseWriter, r *http.Request, parser *httpapi.QueryParamParser) (period aiSpendPeriod, ok bool) {
	period, ok = api.aiSpendPeriod(ctx, rw, r, parser)
	if !ok {
		return aiSpendPeriod{}, false
	}
	// A retention of zero disables purging.
	retention := api.DeploymentValues.AI.BridgeConfig.Retention.Value()
	if retention <= 0 {
		return period, true
	}
	retentionStart := api.Clock.Now().Add(-retention)
	if !period.start.Before(retentionStart) {
		return period, true
	}
	// aiSpendPeriod already rejected a single bound, so period_start means the
	// request supplied the period.
	if r.URL.Query().Has("period_start") {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf("Query parameter \"period_start\" is older than the configured AI Gateway data retention window (%s).", retention),
		})
		return aiSpendPeriod{}, false
	}
	period.start = retentionStart
	return period, true
}

// @Summary Export organization AI spend as CSV
// @Description Returns per-user, per-group, per-model, per-provider, per-client aggregated AI spend for the organization as CSV, built from raw AI Gateway token usage. Usage without a recorded client is reported as Unknown. New columns are only added at the end.
// @Description The optional period_start and period_end query parameters bound the period and are interpreted as UTC. They must be provided together and span at most 31 days. When both are omitted, the current UTC monthly period is used.
// @Description An explicit period_start must fall within the configured AI Gateway data retention window, since older token usage is purged. The default period is narrowed to that window instead, and every row echoes the applied bounds.
// @Description Unknown query parameters are rejected.
// @Description Requires organization-level administrator permissions.
// @ID export-organization-ai-spend-as-csv
// @Security CoderSessionToken
// @Produce text/csv
// @Tags Enterprise
// @Param organization path string true "Organization ID, name, or `default` for the default organization." format(uuid)
// @Param period_start query string false "Inclusive lower bound (RFC3339)" format(date-time)
// @Param period_end query string false "Exclusive upper bound (RFC3339)" format(date-time)
// @Param user_id query string false "Only include spend by this user. Accepts a user ID." format(uuid)
// @Param group_id query string false "Only include spend attributed to this group." format(uuid)
// @Param provider_name query string false "Only include spend through the AI provider with this configured name."
// @Param model query string false "Only include spend on this model."
// @Param client query string false "Only include spend from this client. Use `Unknown` for usage without a recorded client."
// @Success 200
// @Router /api/v2/organizations/{organization}/ai/spend/export [get]
func (api *API) exportOrganizationAISpend(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	logger := api.Logger.With(slog.F("organization_id", org.ID))

	// The export aggregates the whole organization, so require organization-wide
	// read rather than letting the per-row filter narrow it to the caller.
	if !api.Authorize(r, policy.ActionRead, rbac.ResourceGroupMember.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	parser := httpapi.NewQueryParamParser()
	query := r.URL.Query()
	userID := parser.UUID(query, uuid.Nil, "user_id")
	groupID := parser.UUID(query, uuid.Nil, "group_id")
	providerName := parser.String(query, "", "provider_name")
	model := parser.String(query, "", "model")
	client := parser.String(query, "", "client")
	period, ok := api.aiSpendRetainedPeriod(ctx, rw, r, parser)
	if !ok {
		return
	}
	periodStart, periodEnd := period.start, period.end
	logger = logger.With(
		slog.F("period_start", periodStart),
		slog.F("period_end", periodEnd),
	)

	rows, err := api.Database.ExportOrganizationAISpend(ctx, database.ExportOrganizationAISpendParams{
		OrganizationID: org.ID,
		PeriodStart:    periodStart,
		PeriodEnd:      periodEnd,
		UserID:         userID,
		GroupID:        groupID,
		ProviderName:   providerName,
		Model:          model,
		Client:         client,
		LimitOpt:       0,
		OffsetOpt:      0,
	})
	if err != nil {
		logger.Error(ctx, "failed to export organization AI spend", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	start := periodStart.UTC().Format(time.RFC3339)
	end := periodEnd.UTC().Format(time.RFC3339)

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	if err := cw.Write(AISpendExportCSVHeader); err != nil {
		logger.Error(ctx, "failed to write AI spend export header", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	for _, row := range rows {
		if err := cw.Write([]string{
			row.UserID.String(),
			escapeCSVCell(row.Username),
			row.GroupID.UUID.String(),
			escapeCSVCell(row.GroupName),
			row.OrganizationID.String(),
			escapeCSVCell(row.OrganizationName),
			escapeCSVCell(row.Model),
			escapeCSVCell(row.Provider),
			escapeCSVCell(row.ProviderName),
			strconv.FormatInt(row.InputTokens, 10),
			strconv.FormatInt(row.OutputTokens, 10),
			strconv.FormatInt(row.CacheReadTokens, 10),
			strconv.FormatInt(row.CacheWriteTokens, 10),
			strconv.FormatInt(row.CostMicros, 10),
			start,
			end,
			escapeCSVCell(row.Client),
		}); err != nil {
			logger.Error(ctx, "failed to write AI spend export row", slog.Error(err))
			httpapi.InternalServerError(rw, err)
			return
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		logger.Error(ctx, "failed to build AI spend export", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	// Name the file after the organization and period so separate exports stay
	// distinguishable once downloaded.
	filename := fmt.Sprintf("ai-spend-export-%s-%s-to-%s.csv",
		org.Name, periodStart.UTC().Format(time.DateOnly), periodEnd.UTC().Format(time.DateOnly))
	rw.Header().Set("Content-Type", "text/csv; charset=utf-8")
	rw.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	rw.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	rw.WriteHeader(http.StatusOK)
	if _, err := rw.Write(buf.Bytes()); err != nil {
		logger.Error(ctx, "failed to write AI spend export", slog.Error(err))
	}
}

// parseOrganizationAISpendPage reads the limit and offset of an organization
// AI spend page, recording invalid values on the parser.
func parseOrganizationAISpendPage(parser *httpapi.QueryParamParser, query url.Values) codersdk.OrganizationAISpendPage {
	page := codersdk.OrganizationAISpendPage{
		Limit:  int(parser.PositiveInt32(query, defaultOrganizationAISpendLimit, "limit")),
		Offset: int(parser.PositiveInt32(query, 0, "offset")),
	}
	if page.Limit < 1 || page.Limit > maxOrganizationAISpendLimit {
		parser.Errors = append(parser.Errors, codersdk.ValidationError{
			Field:  "limit",
			Detail: fmt.Sprintf("Query param \"limit\" must be in range [1, %d].", maxOrganizationAISpendLimit),
		})
	}
	return page
}

// isStartOfUTCDay reports whether t is exactly 00:00:00 UTC.
func isStartOfUTCDay(t time.Time) bool {
	h, m, s := t.UTC().Clock()
	return h == 0 && m == 0 && s == 0 && t.Nanosecond() == 0
}

// validateUTCDayStart returns a validation error for each period bound that
// is not at 00:00:00 UTC, showing the value from the query.
func validateUTCDayStart(query url.Values, period aiSpendPeriod) []codersdk.ValidationError {
	var validations []codersdk.ValidationError
	for _, bound := range []struct {
		name  string
		value time.Time
	}{
		{name: "period_start", value: period.start},
		{name: "period_end", value: period.end},
	} {
		if !isStartOfUTCDay(bound.value) {
			validations = append(validations, codersdk.ValidationError{
				Field:  bound.name,
				Detail: fmt.Sprintf("Query param %q must have the clock set to 00:00:00 UTC, got %s", bound.name, query.Get(bound.name)),
			})
		}
	}
	return validations
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Get organization AI spend overview
// @Description Returns the AI spend of the organization in the period, read from the daily spend aggregate: the number of users with spend, the total spend of all users, the median spend across users with spend, the daily spend as one interval per UTC day in the period (omitting days after the current day, and with the current day only including the spend recorded so far), and one page of users, most spend first, with the groups their spend was attributed to. The count, totals, and daily spend cover every user with spend.
// @Description The optional period_start and period_end query parameters set the period. They must be provided together, be at 00:00:00 UTC, and span at most 31 days. When both are omitted, the current budget period is used.
// @Description Unknown query parameters are rejected.
// @Description Requires organization-level administrator permissions.
// @ID get-organization-ai-spend-overview
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param period_start query string false "Inclusive lower bound at 00:00:00 UTC (RFC3339)" format(date-time)
// @Param period_end query string false "Exclusive upper bound at 00:00:00 UTC (RFC3339)" format(date-time)
// @Param limit query int false "Page size (default 10, maximum 100)"
// @Param offset query int false "Page offset"
// @Success 200 {object} codersdk.OrganizationAISpendOverview
// @Router /api/experimental/organizations/{organization}/ai/spend [get]
// @x-apidocgen {"skip": true}
func (api *API) organizationAISpend(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	logger := api.Logger.With(slog.F("organization_id", org.ID))

	// dbauthz enforces the same organization-wide read, but checking here
	// first answers with 403 instead of an internal error.
	if !api.Authorize(r, policy.ActionRead, rbac.ResourceGroupMember.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	query := r.URL.Query()
	parser := httpapi.NewQueryParamParser()
	page := parseOrganizationAISpendPage(parser, query)
	period, ok := api.aiSpendPeriod(ctx, rw, r, parser)
	if !ok {
		return
	}
	// The daily spend aggregate holds whole UTC days. The default budget
	// period always starts and ends at 00:00:00 UTC.
	if validations := validateUTCDayStart(query, period); len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Query parameters have invalid values.",
			Validations: validations,
		})
		return
	}
	logger = logger.With(
		slog.F("period_start", period.start),
		slog.F("period_end", period.end),
	)

	// queryEnd caps the period end at the end of today, since later days have
	// no spend yet. A past period keeps its end, and a future period reads no
	// days.
	queryEnd := dbtime.StartOfDay(api.Clock.Now().UTC()).AddDate(0, 0, 1)
	if period.end.Before(queryEnd) {
		queryEnd = period.end
	}
	if queryEnd.Before(period.start) {
		queryEnd = period.start
	}

	var (
		daily  []database.GetOrganizationAISpendPerDayRow
		totals database.GetOrganizationAISpendTotalsRow
		users  []database.ListOrganizationAISpendPerUserRow
	)
	// Read every query from one snapshot, so the daily spend, totals, and
	// users agree even while new spend is being recorded.
	err := api.Database.InTx(func(db database.Store) error {
		var err error
		daily, err = db.GetOrganizationAISpendPerDay(ctx, database.GetOrganizationAISpendPerDayParams{
			OrganizationID: org.ID,
			PeriodStart:    period.start,
			PeriodEnd:      queryEnd,
		})
		if err != nil {
			return xerrors.Errorf("get organization AI spend per day: %w", err)
		}
		totals, err = db.GetOrganizationAISpendTotals(ctx, database.GetOrganizationAISpendTotalsParams{
			OrganizationID: org.ID,
			PeriodStart:    period.start,
			PeriodEnd:      queryEnd,
		})
		if err != nil {
			return xerrors.Errorf("get organization AI spend totals: %w", err)
		}
		users, err = db.ListOrganizationAISpendPerUser(ctx, database.ListOrganizationAISpendPerUserParams{
			OrganizationID: org.ID,
			PeriodStart:    period.start,
			PeriodEnd:      queryEnd,
			// #nosec G115 - The limit is capped above and the offset is parsed as int32.
			LimitOpt: int32(page.Limit),
			// #nosec G115 - The limit is capped above and the offset is parsed as int32.
			OffsetOpt: int32(page.Offset),
		})
		if err != nil {
			return xerrors.Errorf("list organization AI spend per user: %w", err)
		}
		return nil
	}, &database.TxOptions{
		Isolation:    sql.LevelRepeatableRead,
		ReadOnly:     true,
		TxIdentifier: "organization_ai_spend_overview",
	})
	if err != nil {
		logger.Error(ctx, "failed to get organization AI spend overview", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	overview := codersdk.OrganizationAISpendOverview{
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{PeriodStart: period.start, PeriodEnd: period.end},
		Count:               totals.UserCount,
		Totals: codersdk.OrganizationAISpendOverviewTotals{
			SpendMicros:       totals.SpendMicros,
			MedianSpendMicros: totals.MedianSpendMicros,
		},
		Intervals: db2sdk.OrganizationAISpendOverviewIntervals(daily),
		Users:     db2sdk.OrganizationAISpendOverviewUsers(users),
	}
	httpapi.Write(ctx, rw, http.StatusOK, overview)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary List organization AI spend by user
// @Description Returns one page of per-user AI spend for the organization, most expensive first, built from the same raw AI Gateway token usage as the CSV export so the two reconcile. Each user lists their spend per provider, model, and client, most expensive first, and the number of models with unpriced usage. The response carries the user count, total spend, and whether any usage is unpriced over every matching user.
// @Description The optional period_start and period_end query parameters bound the period and are interpreted as UTC. They must be provided together and span at most 31 days. When both are omitted, the current UTC monthly period is used.
// @Description An explicit period_start must fall within the configured AI Gateway data retention window, since older token usage is purged. The default period is narrowed to that window instead. The response echoes the applied bounds and, when retention is enabled, the start of the retention window.
// @Description The optional user_ids, group_id, provider_name, model, and client query parameters restrict the spend report to usage matching all supplied filters. Use client=Unknown for usage with an unknown or missing client.
// @Description Unknown query parameters are rejected.
// @Description Requires organization-level administrator permissions.
// @ID list-organization-ai-spend-by-user
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param period_start query string false "Inclusive lower bound (RFC3339)" format(date-time)
// @Param period_end query string false "Exclusive upper bound (RFC3339)" format(date-time)
// @Param user_ids query string false "Comma-separated list of user IDs (maximum 100)"
// @Param group_id query string false "Effective group ID" format(uuid)
// @Param provider_name query string false "Only include usage through this provider configuration name"
// @Param model query string false "Only include usage of this model"
// @Param client query string false "Only include usage from this client. Unknown matches usage without a recorded client."
// @Param limit query int false "Page size (default 10, maximum 100)"
// @Param offset query int false "Page offset"
// @Success 200 {object} codersdk.OrganizationAISpendReport
// @Router /api/experimental/organizations/{organization}/ai/spend/users [get]
// @x-apidocgen {"skip": true}
func (api *API) organizationAISpendUsers(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	logger := api.Logger.With(slog.F("organization_id", org.ID))

	// dbauthz enforces the same organization-wide read; checking here first
	// answers with 403 instead of an internal error.
	if !api.Authorize(r, policy.ActionRead, rbac.ResourceGroupMember.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	query := r.URL.Query()
	parser := httpapi.NewQueryParamParser()
	page := parseOrganizationAISpendPage(parser, query)
	userIDs := parser.UUIDs(query, nil, "user_ids")
	if len(userIDs) > maxAISpendUserIDs {
		parser.Errors = append(parser.Errors, codersdk.ValidationError{
			Field: "user_ids",
			Detail: fmt.Sprintf(
				"user_ids has %d entries, maximum is %d.",
				len(userIDs), maxAISpendUserIDs,
			),
		})
	}
	groupID := parser.UUID(query, uuid.Nil, "group_id")
	// An empty dimension matches every request.
	providerName := parser.String(query, "", "provider_name")
	model := parser.String(query, "", "model")
	client := parser.String(query, "", "client")
	period, ok := api.aiSpendRetainedPeriod(ctx, rw, r, parser)
	if !ok {
		return
	}
	logger = logger.With(
		slog.F("period_start", period.start),
		slog.F("period_end", period.end),
	)

	params := database.ListOrganizationAISpendUsersParams{
		OrganizationID: org.ID,
		PeriodStart:    period.start,
		PeriodEnd:      period.end,
		UserIds:        userIDs,
		GroupID:        groupID,
		ProviderName:   providerName,
		Model:          model,
		Client:         client,
		// #nosec G115 - The limit is capped above and the offset is parsed as int32.
		LimitOpt: int32(page.Limit),
		// #nosec G115 - The limit is capped above and the offset is parsed as int32.
		OffsetOpt: int32(page.Offset),
	}
	rows, err := api.Database.ListOrganizationAISpendUsers(ctx, params)
	if err != nil {
		logger.Error(ctx, "failed to list organization AI spend users", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	// Every row carries the window totals, so a page past the last user has
	// no row to carry them; read them from the first page instead.
	totals := rows
	if len(rows) == 0 && page.Offset > 0 {
		params.LimitOpt, params.OffsetOpt = 1, 0
		totals, err = api.Database.ListOrganizationAISpendUsers(ctx, params)
		if err != nil {
			logger.Error(ctx, "failed to read organization AI spend totals", slog.Error(err))
			httpapi.InternalServerError(rw, err)
			return
		}
	}
	users, err := db2sdk.OrganizationAISpendUsers(rows)
	if err != nil {
		logger.Error(ctx, "failed to convert organization AI spend users", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	report := codersdk.OrganizationAISpendReport{
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{PeriodStart: period.start, PeriodEnd: period.end},
		Users:               users,
	}
	if len(totals) > 0 {
		report.Count = totals[0].Count
		report.Totals = codersdk.OrganizationAISpendTotals{
			CostMicros:       totals[0].TotalCostMicros,
			HasUnpricedUsage: totals[0].TotalHasUnpricedUsage,
		}
	}
	httpapi.Write(ctx, rw, http.StatusOK, report)
}

// @Summary Get group AI spend
// @Description Returns the AI spend limit and aggregate spend for the group.
// @ID get-group-ai-spend
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param group path string true "Group ID" format(uuid)
// @Success 200 {object} codersdk.GroupAISpend
// @Router /api/v2/groups/{group}/ai/spend [get]
func (api *API) groupAISpend(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	group := httpmw.GroupParam(r)
	logger := api.Logger.With(slog.F("group_id", group.ID))

	periodWindow, err := api.currentAIBudgetWindow()
	if err != nil {
		logger.Error(ctx, "failed to compute AI budget period", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	logger = logger.With(
		slog.F("period_start", periodWindow.Start),
		slog.F("period_end", periodWindow.End),
	)

	rows, err := api.Database.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
		OrganizationID: group.OrganizationID,
		GroupIds:       []uuid.UUID{group.ID},
		PeriodStart:    periodWindow.Start,
	})
	if err != nil {
		logger.Error(ctx, "failed to get group AI spend", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	// Read access was already established when the group was extracted from
	// the route, so the query only returns no rows when the group was deleted
	// in between.
	if len(rows) == 0 {
		httpapi.ResourceNotFound(rw)
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.GroupAISpend{
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{
			PeriodStart: periodWindow.Start,
			PeriodEnd:   periodWindow.End,
		},
		OrganizationGroupAISpend: db2sdk.OrganizationGroupAISpend(rows[0]),
	})
}

// @Summary Get group members AI spend by organization
// @Description Returns aggregate AI spend attributed to the group per requested user.
// @Description A maximum of 100 user IDs may be requested per call, and requests with more are rejected, so callers are expected to batch across multiple requests.
// @Description User IDs that are not members of the group, or that the caller has no read access to, are silently omitted.
// @ID get-group-members-ai-spend-by-organization
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID, name, or `default` for the default organization." format(uuid)
// @Param groupName path string true "Group name in the organization. Matching is case-insensitive."
// @Param user_ids query string true "Comma-separated list of user IDs (maximum 100)"
// @Success 200 {object} codersdk.GroupMembersAISpend
// @Router /api/v2/organizations/{organization}/groups/{groupName}/members/ai/spend [get]
func (api *API) groupMembersAISpendByOrganization(rw http.ResponseWriter, r *http.Request) {
	api.groupMembersAISpend(rw, r)
}

// @Summary Get group members AI spend
// @Description Returns aggregate AI spend attributed to the group per requested user.
// @Description A maximum of 100 user IDs may be requested per call, and requests with more are rejected, so callers are expected to batch across multiple requests.
// @Description User IDs that are not members of the group, or that the caller has no read access to, are silently omitted.
// @ID get-group-members-ai-spend
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param group path string true "Group ID" format(uuid)
// @Param user_ids query string true "Comma-separated list of user IDs (maximum 100)"
// @Success 200 {object} codersdk.GroupMembersAISpend
// @Router /api/v2/groups/{group}/members/ai/spend [get]
func (api *API) groupMembersAISpend(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	group := httpmw.GroupParam(r)
	logger := api.Logger.With(slog.F("group_id", group.ID))

	parser := httpapi.NewQueryParamParser()
	parser.RequiredNotEmpty("user_ids")
	userIDs := parser.UUIDs(r.URL.Query(), nil, "user_ids")
	if len(userIDs) > maxAISpendUserIDs {
		parser.Errors = append(parser.Errors, codersdk.ValidationError{
			Field: "user_ids",
			Detail: fmt.Sprintf(
				"user_ids has %d entries, maximum is %d.",
				len(userIDs), maxAISpendUserIDs,
			),
		})
	}
	parser.ErrorExcessParams(r.URL.Query())
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Query parameters have invalid values.",
			Validations: parser.Errors,
		})
		return
	}

	periodWindow, err := api.currentAIBudgetWindow()
	if err != nil {
		logger.Error(ctx, "failed to compute AI budget period", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	logger = logger.With(
		slog.F("period_start", periodWindow.Start),
		slog.F("period_end", periodWindow.End),
	)

	rows, err := api.Database.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
		GroupID:     group.ID,
		UserIds:     userIDs,
		PeriodStart: periodWindow.Start,
	})
	if err != nil {
		logger.Error(ctx, "failed to get group members AI spend", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	resp := codersdk.GroupMembersAISpend{
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{
			PeriodStart: periodWindow.Start,
			PeriodEnd:   periodWindow.End,
		},
		Members: make([]codersdk.GroupMemberAISpend, 0, len(rows)),
	}
	for _, row := range rows {
		resp.Members = append(resp.Members, db2sdk.GroupMemberAISpend(row, group.ID))
	}

	httpapi.Write(ctx, rw, http.StatusOK, resp)
}
