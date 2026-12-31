package coderd

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/xerrors"
	"tailscale.com/tailcfg"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/buildinfo"
	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/appearance"
	agplaudit "github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/boundaryusage"
	agplconnectionlog "github.com/coder/coder/v2/coderd/connectionlog"
	"github.com/coder/coder/v2/coderd/cryptokeys"
	"github.com/coder/coder/v2/coderd/database"
	agpldbauthz "github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/entitlements"
	"github.com/coder/coder/v2/coderd/healthcheck"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/idpsync"
	"github.com/coder/coder/v2/coderd/nats"
	agplportsharing "github.com/coder/coder/v2/coderd/portsharing"
	"github.com/coder/coder/v2/coderd/pproflabel"
	agplprebuilds "github.com/coder/coder/v2/coderd/prebuilds"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	agplschedule "github.com/coder/coder/v2/coderd/schedule"
	agplusage "github.com/coder/coder/v2/coderd/usage"
	"github.com/coder/coder/v2/coderd/wsbuilder"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/aiseats"
	"github.com/coder/coder/v2/enterprise/coderd/connectionlog"
	"github.com/coder/coder/v2/enterprise/coderd/dbauthz"
	"github.com/coder/coder/v2/enterprise/coderd/enidpsync"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/enterprise/coderd/portsharing"
	"github.com/coder/coder/v2/enterprise/coderd/prebuilds"
	"github.com/coder/coder/v2/enterprise/coderd/proxyhealth"
	"github.com/coder/coder/v2/enterprise/coderd/schedule"
	"github.com/coder/coder/v2/enterprise/coderd/usage"
	entchatd "github.com/coder/coder/v2/enterprise/coderd/x/chatd"
	"github.com/coder/coder/v2/enterprise/dbcrypt"
	"github.com/coder/coder/v2/enterprise/derpmesh"
	"github.com/coder/coder/v2/enterprise/replicasync"
	"github.com/coder/coder/v2/enterprise/tailnet"
	"github.com/coder/coder/v2/enterprise/trialer"
	"github.com/coder/coder/v2/provisionerd/proto"
	agpltailnet "github.com/coder/coder/v2/tailnet"
	"github.com/coder/quartz"
)

// New constructs an Enterprise coderd API instance.
// This handler is designed to wrap the AGPL Coder code and
// layer Enterprise functionality on top as much as possible.
func New(ctx context.Context, options *Options) (_ *API, err error) {
	if options.EntitlementsUpdateInterval == 0 {
		// The postRefreshEntitlements doc comment and @Description in
		// licenses.go state this interval.
		options.EntitlementsUpdateInterval = 10 * time.Minute
	}
	if options.LicenseKeys == nil {
		options.LicenseKeys = Keys
	}
	if options.Options == nil {
		options.Options = &coderd.Options{}
	}
	if options.PrometheusRegistry == nil {
		options.PrometheusRegistry = prometheus.NewRegistry()
	}
	if options.Authorizer == nil {
		options.Authorizer = rbac.NewCachingAuthorizer(options.PrometheusRegistry)
		if buildinfo.IsDev() {
			options.Authorizer = rbac.Recorder(options.Authorizer)
		}
	}
	if options.ReplicaErrorGracePeriod == 0 {
		// This will prevent the error from being shown for a minute
		// from when an additional replica was started.
		options.ReplicaErrorGracePeriod = time.Minute
	}
	if options.Entitlements == nil {
		options.Entitlements = entitlements.New()
	}
	if options.UsageInserter == nil {
		options.UsageInserter = &atomic.Pointer[agplusage.Inserter]{}
	}
	if options.UsageInserter.Load() == nil {
		collector := usage.NewDBInserter()
		options.UsageInserter.Store(&collector)
	}

	ctx, cancelFunc := context.WithCancel(ctx)
	defer func() {
		if err != nil {
			cancelFunc()
		}
	}()

	if options.ExternalTokenEncryption == nil {
		options.ExternalTokenEncryption = make([]dbcrypt.Cipher, 0)
	}
	// Database encryption is an enterprise feature, but as checking license entitlements
	// depends on the database, we end up in a chicken-and-egg situation. To avoid this,
	// we always enable it but only soft-enforce it.
	if len(options.ExternalTokenEncryption) > 0 {
		var keyDigests []string
		for _, cipher := range options.ExternalTokenEncryption {
			keyDigests = append(keyDigests, cipher.HexDigest())
		}
		options.Logger.Info(ctx, "database encryption enabled", slog.F("keys", keyDigests))
	}

	cryptDB, err := dbcrypt.New(ctx, options.Database, options.ExternalTokenEncryption...)
	if err != nil {
		cancelFunc()
		// If we fail to initialize the database, it's likely that the
		// database is encrypted with an unknown external token encryption key.
		// This is a fatal error.
		var derr *dbcrypt.DecryptFailedError
		if xerrors.As(err, &derr) {
			return nil, xerrors.Errorf("database encrypted with unknown key, either add the key or see https://coder.com/docs/admin/security/database-encryption#disabling-encryption: %w", derr)
		}
		return nil, xerrors.Errorf("init database encryption: %w", err)
	}

	options.Database = cryptDB

	if options.IDPSync == nil {
		options.IDPSync = enidpsync.NewSync(options.Authorizer, options.Logger, options.RuntimeConfig, options.Entitlements, idpsync.FromDeploymentValues(options.DeploymentValues))
	}

	if options.ConnectionLogger == nil {
		connLogger := connectionlog.New(
			connectionlog.NewDBBatcher(ctx, options.Database, options.Logger),
			connectionlog.NewSlogBackend(options.Logger),
		)
		options.ConnectionLogger = connLogger
	}

	meshTLSConfig, err := replicasync.CreateDERPMeshTLSConfig(options.AccessURL.Hostname(), options.TLSCertificates)
	if err != nil {
		return nil, xerrors.Errorf("create DERP mesh TLS config: %w", err)
	}

	quotaMetrics, err := newQuotaCommitMetrics(options.PrometheusRegistry)
	if err != nil {
		return nil, xerrors.Errorf("register workspace quota metrics: %w", err)
	}

	var replicaManagerPtr atomic.Pointer[replicasync.Manager]
	var api *API
	resolveReplicaAddress := func(
		_ context.Context,
		replicaID uuid.UUID,
	) (string, bool) {
		if api != nil && api.AGPL != nil && replicaID == api.AGPL.ID && api.AGPL.AccessURL != nil {
			return api.AGPL.AccessURL.String(), true
		}
		manager := replicaManagerPtr.Load()
		if manager == nil {
			return "", false
		}
		for _, replica := range manager.AllPrimary() {
			if replica.ID != replicaID {
				continue
			}
			relayAddress := strings.TrimSpace(replica.RelayAddress)
			if relayAddress == "" {
				return "", false
			}
			return relayAddress, true
		}
		return "", false
	}

	api = &API{
		ctx:     ctx,
		cancel:  cancelFunc,
		Options: options,
		provisionerDaemonAuth: &provisionerDaemonAuth{
			psk:        options.ProvisionerDaemonPSK,
			authorizer: options.Authorizer,
			db:         options.Database,
		},
		licenseMetricsCollector: &license.MetricsCollector{
			Entitlements: options.Entitlements,
		},
		quotaLocks:   newQuotaLocks(),
		quotaSlots:   newQuotaCommitSlots(quotaCommitSlotCount(options.DeploymentValues.PostgresConnMaxOpen.Value())),
		quotaMetrics: quotaMetrics,
	}
	// This must happen before coderd initialization!
	options.PostAuthAdditionalHeadersFunc = api.writeEntitlementWarningsHeader

	// Wire up enterprise chat subscription with cross-replica relay
	// and pubsub coordination. Must be set before coderd.New so the
	// chat processor receives it.
	replicaHTTPClient := replicaRelayHTTPClient(options.HTTPClient, meshTLSConfig)
	if replicaHTTPClient == nil {
		replicaHTTPClient = options.HTTPClient
	}
	if replicaHTTPClient == nil {
		replicaHTTPClient = http.DefaultClient
	}
	// Use a closure that captures api by reference so it can access
	// api.AGPL.ID after coderd.New is called. The parts dialer is
	// only invoked from stream subscriptions, which happen after init.
	options.ChatStreamPartsDialer = entchatd.NewStreamPartsDialer(entchatd.StreamPartsDialerConfig{
		ResolveReplicaAddress: resolveReplicaAddress,
		ReplicaHTTPClient:     replicaHTTPClient,
		ReplicaIDFn: func() uuid.UUID {
			return api.AGPL.ID
		},
	})

	options.ChatAgentCapacityUnlock = entchatd.NewAgentCapacityUnlock(options.Entitlements)

	api.AGPL = coderd.New(options.Options)
	api.aiSeatTracker = aiseats.New(options.Database, api.Logger.Named("aiseats"), quartz.NewReal(), &api.AGPL.Auditor)
	api.trialer = trialer.New(options.Database, trialer.LicenseRequestURL, options.LicenseKeys)
	api.AGPL.AISeatTracker = api.aiSeatTracker
	defer func() {
		if err != nil {
			_ = api.Close()
		}
	}()

	api.AGPL.ParseLicenseClaims = func(rawJWT string) (email string, trial bool, err error) {
		c, err := license.ParseClaims(rawJWT, Keys)
		if err != nil {
			return "", false, err
		}
		return c.Subject, c.Trial, nil
	}
	api.AGPL.SiteHandler.RegionsFetcher = func(ctx context.Context) (any, error) {
		// If the user can read the workspace proxy resource, return that.
		// If not, always default to the regions.
		actor, ok := agpldbauthz.ActorFromContext(ctx)
		if ok && api.Authorizer.Authorize(ctx, actor, policy.ActionRead, rbac.ResourceWorkspaceProxy) == nil {
			return api.fetchWorkspaceProxies(ctx)
		}
		return api.fetchRegions(ctx)
	}
	api.tailnetService, err = tailnet.NewClientService(agpltailnet.ClientServiceOptions{
		Logger:                  api.Logger.Named("tailnetclient"),
		CoordPtr:                &api.AGPL.TailnetCoordinator,
		DERPMapUpdateFrequency:  api.DERPMapUpdateFrequency,
		DERPMapFn:               api.AGPL.DERPMap,
		NetworkTelemetryHandler: api.AGPL.NetworkTelemetryBatcher.Handler,
		ResumeTokenProvider:     api.AGPL.CoordinatorResumeTokenProvider,
	})
	if err != nil {
		api.Logger.Fatal(api.ctx, "failed to initialize tailnet client service", slog.Error(err))
	}

	oauthConfigs := &httpmw.OAuth2Configs{
		Github: options.GithubOAuth2Config,
		OIDC:   options.OIDCConfig,
	}
	apiKeyMiddleware := httpmw.ExtractAPIKeyMW(httpmw.ExtractAPIKeyConfig{
		DB:                            options.Database,
		ActivateDormantUser:           coderd.ActivateDormantUser(options.Logger, &api.AGPL.Auditor, options.Database),
		OAuth2Configs:                 oauthConfigs,
		RedirectToLogin:               false,
		DisableSessionExpiryRefresh:   options.DeploymentValues.Sessions.DisableExpiryRefresh.Value(),
		Optional:                      false,
		SessionTokenFunc:              nil, // Default behavior
		PostAuthAdditionalHeadersFunc: options.PostAuthAdditionalHeadersFunc,
	})
	apiKeyMiddlewareOptional := httpmw.ExtractAPIKeyMW(httpmw.ExtractAPIKeyConfig{
		DB:                            options.Database,
		OAuth2Configs:                 oauthConfigs,
		RedirectToLogin:               false,
		DisableSessionExpiryRefresh:   options.DeploymentValues.Sessions.DisableExpiryRefresh.Value(),
		Optional:                      true,
		SessionTokenFunc:              nil, // Default behavior
		PostAuthAdditionalHeadersFunc: options.PostAuthAdditionalHeadersFunc,
	})

	deploymentID, err := options.Database.GetDeploymentID(ctx)
	if err != nil {
		return nil, xerrors.Errorf("failed to get deployment ID: %w", err)
	}

	api.AGPL.RefreshEntitlements = func(ctx context.Context) error {
		return api.refreshEntitlements(ctx)
	}

	// Legacy aibridge routes: kept for backward compatibility.
	// New endpoints should be added to /ai-gateway only.
	api.AGPL.APIHandler.Group(func(r chi.Router) {
		r.Route("/aibridge", aibridgeHTTPHandler(api, apiKeyMiddleware))
	})

	api.AGPL.APIHandler.Group(func(r chi.Router) {
		r.Route("/aibridge/proxy", aibridgeProxyHTTPHandler(api, apiKeyMiddleware))
	})

	// AI Gateway routes: canonical aliases for the aibridge endpoints.
	api.AGPL.APIHandler.Group(func(r chi.Router) {
		r.Route("/ai-gateway", aiGatewayHTTPHandler(api, apiKeyMiddleware))
	})

	api.AGPL.APIHandler.Group(func(r chi.Router) {
		r.Route("/ai-gateway/proxy", aiGatewayProxyHTTPHandler(api, apiKeyMiddleware))
	})

	api.AGPL.APIHandler.Group(func(r chi.Router) {
		r.Route("/ai-gateway/keys", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
			)
			r.Get("/", api.aiGatewayKeys)
			r.Post("/", api.postAIGatewayKey)
			r.Delete("/{key}", api.deleteAIGatewayKey)
		})
	})

	// /ai-gateway/serve provides the DRPC-over-WebSocket that standalone AI Gateway
	// replicas connect to. It authenticates with a gateway key instead of a user session.
	api.AGPL.APIHandler.Group(func(r chi.Router) {
		r.Route("/ai-gateway/serve", func(r chi.Router) {
			r.Use(
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
			)
			r.Get("/", api.aiGatewayServe)
		})
	})

	api.AGPL.ExperimentalHandler.Group(func(r chi.Router) {
		r.Route("/ai-gateway/retention", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
			)
			r.Get("/", api.aiGatewayRetention)
		})
		r.Route("/ai/model-prices", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
			)
			r.Get("/", api.listAIModelPrices)
			r.Post("/", api.upsertAIModelPrices)
		})
		r.Route("/organizations/{organization}/ai/model-prices", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				httpmw.ExtractOrganizationParam(api.Database),
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
			)
			r.Get("/unpriced", api.organizationUnpricedAIModels)
		})
		r.Route("/organizations/{organization}/ai/models", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				httpmw.ExtractOrganizationParam(api.Database),
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
			)
			r.Get("/", api.listOrganizationAIModels)
			r.Post("/", api.createOrganizationAIModel)
			r.Get("/{aimodel}", api.organizationAIModel)
			r.Put("/{aimodel}/price", api.putOrganizationAIModelPrice)
			r.Delete("/{aimodel}/price", api.deleteOrganizationAIModelPrice)
			r.Get("/{aimodel}/allowlist", api.organizationAIModelAllowlist)
			r.Put("/{aimodel}/allowlist", api.putOrganizationAIModelAllowlist)
			r.Put("/{aimodel}/allowlist/groups/{group}", api.putOrganizationAIModelAllowlistGroup)
			r.Delete("/{aimodel}/allowlist/groups/{group}", api.deleteOrganizationAIModelAllowlistGroup)
		})
		r.Route("/organizations/{organization}/groups/{groupName}/ai/models", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.templateRBACEnabledMW,
				httpmw.ExtractOrganizationParam(api.Database),
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
				httpmw.ExtractGroupByNameParam(api.Database),
			)
			r.Get("/", api.groupAIModels)
		})
		r.Route("/organizations/{organization}/ai/spend", func(r chi.Router) {
			// AI cost controls are a paid feature (AI Governance).
			r.Use(
				apiKeyMiddleware,
				httpmw.ExtractOrganizationParam(api.Database),
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
			)
			r.Get("/", api.organizationAISpend)
			r.Get("/users", api.organizationAISpendUsers)
		})
	})

	api.AGPL.APIHandler.Group(func(r chi.Router) {
		r.Get("/entitlements", api.serveEntitlements)
		// /regions overrides the AGPL /regions endpoint
		r.Group(func(r chi.Router) {
			r.Use(apiKeyMiddleware)
			r.Get("/regions", api.regions)
		})
		r.Route("/replicas", func(r chi.Router) {
			r.Use(apiKeyMiddleware)
			r.Get("/", api.replicas)
		})
		r.Route("/connectionlog", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureConnectionLog),
			)
			r.Get("/", api.connectionLogs)
		})
		r.Route("/agent-firewall", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureBoundary),
			)
			r.Route("/sessions/{id}", func(r chi.Router) {
				r.Get("/", api.agentFirewallSessionByID)
				r.Get("/logs", api.agentFirewallSessionLogs)
			})
		})
		r.Route("/licenses", func(r chi.Router) {
			r.Use(apiKeyMiddleware)
			r.Post("/refresh-entitlements", api.postRefreshEntitlements)
			r.Post("/", api.postLicense)
			r.Post("/trial", api.postTrialLicense)
			r.Get("/", api.licenses)
			r.Delete("/{id}", api.deleteLicense)
		})
		r.Route("/applications/reconnecting-pty-signed-token", func(r chi.Router) {
			r.Use(apiKeyMiddleware)
			r.Post("/", api.reconnectingPTYSignedToken)
		})
		r.Route("/workspaceproxies", func(r chi.Router) {
			r.Use(
				api.RequireFeatureMW(codersdk.FeatureWorkspaceProxy),
			)
			r.Group(func(r chi.Router) {
				r.Use(
					apiKeyMiddleware,
				)
				r.Post("/", api.postWorkspaceProxy)
				r.Get("/", api.workspaceProxies)
			})
			r.Route("/me", func(r chi.Router) {
				r.Use(
					httpmw.ExtractWorkspaceProxy(httpmw.ExtractWorkspaceProxyConfig{
						DB:       options.Database,
						Optional: false,
					}),
				)
				r.Get("/coordinate", api.workspaceProxyCoordinate)
				r.Post("/issue-signed-app-token", api.workspaceProxyIssueSignedAppToken)
				r.Post("/app-stats", api.workspaceProxyReportAppStats)
				r.Post("/register", api.workspaceProxyRegister)
				r.Post("/deregister", api.workspaceProxyDeregister)
				r.Get("/crypto-keys", api.workspaceProxyCryptoKeys)
			})
			r.Route("/{workspaceproxy}", func(r chi.Router) {
				r.Use(
					apiKeyMiddleware,
					httpmw.ExtractWorkspaceProxyParam(api.Database, deploymentID, api.AGPL.PrimaryWorkspaceProxy),
				)

				r.Get("/", api.workspaceProxy)
				r.Patch("/", api.patchWorkspaceProxy)
				r.Delete("/", api.deleteWorkspaceProxy)
			})
		})

		r.Group(func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureMultipleOrganizations),
			)
			r.Post("/organizations", api.postOrganizations)
		})

		r.Group(func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureMultipleOrganizations),
				httpmw.ExtractOrganizationParam(api.Database),
			)
			r.Patch("/organizations/{organization}", api.patchOrganization)
			r.Delete("/organizations/{organization}", api.deleteOrganization)
		})

		r.Group(func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureCustomRoles),
				httpmw.ExtractOrganizationParam(api.Database),
			)
			r.Post("/organizations/{organization}/members/roles", api.postOrgRoles)
			r.Put("/organizations/{organization}/members/roles", api.putOrgRoles)
			r.Delete("/organizations/{organization}/members/roles/{roleName}", api.deleteOrgRole)
		})

		r.Group(func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
			)
			r.Route("/settings/idpsync", func(r chi.Router) {
				r.Route("/organization", func(r chi.Router) {
					r.Get("/", api.organizationIDPSyncSettings)
					r.Patch("/", api.patchOrganizationIDPSyncSettings)
					r.Patch("/config", api.patchOrganizationIDPSyncConfig)
					r.Patch("/mapping", api.patchOrganizationIDPSyncMapping)
				})

				r.Get("/available-fields", api.deploymentIDPSyncClaimFields)
				r.Get("/field-values", api.deploymentIDPSyncClaimFieldValues)
			})
		})

		r.Group(func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				httpmw.ExtractOrganizationParam(api.Database),
			)
			r.Route("/organizations/{organization}/settings", func(r chi.Router) {
				r.Get("/idpsync/groups", api.groupIDPSyncSettings)
				r.Patch("/idpsync/groups", api.patchGroupIDPSyncSettings)
				r.Patch("/idpsync/groups/config", api.patchGroupIDPSyncConfig)
				r.Patch("/idpsync/groups/mapping", api.patchGroupIDPSyncMapping)

				r.Get("/idpsync/roles", api.roleIDPSyncSettings)
				r.Patch("/idpsync/roles", api.patchRoleIDPSyncSettings)
				r.Patch("/idpsync/roles/config", api.patchRoleIDPSyncConfig)
				r.Patch("/idpsync/roles/mapping", api.patchRoleIDPSyncMapping)

				r.Get("/idpsync/available-fields", api.organizationIDPSyncClaimFields)
				r.Get("/idpsync/field-values", api.organizationIDPSyncClaimFieldValues)

				r.Route("/workspace-sharing", func(r chi.Router) {
					r.Get("/", api.workspaceSharingSettings)
					r.Patch("/", api.patchWorkspaceSharingSettings)
				})
			})
		})

		r.Group(func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				httpmw.ExtractOrganizationParam(api.Database),
				// Intentionally using ExtractUser instead of ExtractMember.
				// It is possible for a member to be removed from an org, in which
				// case their orphaned workspaces still exist. We only need
				// the user_id for the query.
				httpmw.ExtractUserParam(api.Database),
			)
			r.Get("/organizations/{organization}/members/{user}/workspace-quota", api.workspaceQuota)
		})

		r.Group(func(r chi.Router) {
			// AI cost controls are a paid feature (AI Governance).
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
				httpmw.ExtractOrganizationParam(api.Database),
				httpmw.ExtractOrganizationMemberParam(api.Database),
			)
			r.Get("/organizations/{organization}/members/{user}/ai/spend", api.organizationMemberAISpendStatus)
		})

		r.Route("/organizations/{organization}/groups", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.templateRBACEnabledMW,
				httpmw.ExtractOrganizationParam(api.Database),
			)
			r.Post("/", api.postGroupByOrganization)
			r.Get("/", api.groupsByOrganization)
			r.Route("/ai/spend", func(r chi.Router) {
				// AI cost controls are a paid feature (AI Governance).
				r.Use(
					api.RequireFeatureMW(codersdk.FeatureAIBridge),
				)
				r.Get("/", api.organizationGroupsAISpend)
			})
			r.Route("/{groupName}", func(r chi.Router) {
				r.Use(
					httpmw.ExtractGroupByNameParam(api.Database),
				)

				r.Get("/", api.groupByOrganization)
				r.Get("/members", api.groupMembersByOrganization)
				r.Route("/members/ai/spend", func(r chi.Router) {
					// AI cost controls are a paid feature (AI Governance).
					r.Use(
						api.RequireFeatureMW(codersdk.FeatureAIBridge),
					)
					r.Get("/", api.groupMembersAISpendByOrganization)
				})
			})
		})
		r.Route("/organizations/{organization}/paginated-groups", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.templateRBACEnabledMW,
				httpmw.ExtractOrganizationParam(api.Database),
			)
			r.Get("/", api.paginatedGroups)
		})
		r.Route("/organizations/{organization}/ai/spend", func(r chi.Router) {
			// AI cost controls are a paid feature (AI Governance).
			r.Use(
				apiKeyMiddleware,
				httpmw.ExtractOrganizationParam(api.Database),
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
			)
			r.Get("/export", api.exportOrganizationAISpend)
		})
		r.Route("/provisionerkeys", func(r chi.Router) {
			r.Use(
				httpmw.ExtractProvisionerDaemonAuthenticated(httpmw.ExtractProvisionerAuthConfig{
					DB:       api.Database,
					Optional: false,
				}),
			)
			r.Get("/{provisionerkey}", api.fetchProvisionerKey)
		})
		r.Route("/organizations/{organization}/provisionerkeys", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				httpmw.ExtractOrganizationParam(api.Database),
				api.RequireFeatureMW(codersdk.FeatureExternalProvisionerDaemons),
			)
			r.Get("/", api.provisionerKeys)
			r.Post("/", api.postProvisionerKey)
			r.Get("/daemons", api.provisionerKeyDaemons)
			r.Route("/{provisionerkey}", func(r chi.Router) {
				r.Use(
					httpmw.ExtractProvisionerKeyParam(options.Database),
				)
				r.Delete("/", api.deleteProvisionerKey)
			})
		})
		// TODO: provisioner daemons are not scoped to organizations in the database, so placing them
		// under an organization route doesn't make sense.  In order to allow the /serve endpoint to
		// work with a pre-shared key (PSK) without an API key, these routes will simply ignore the
		// value of {organization}.  That is, the route will work with any organization ID, whether or
		// not it exits.  This doesn't leak any information about the existence of organizations, so is
		// fine from a security perspective, but might be a little surprising.
		//
		// We may in future decide to scope provisioner daemons to organizations, so we'll keep the API
		// route as is.
		r.Route("/organizations/{organization}/provisionerdaemons/serve", func(r chi.Router) {
			r.Use(
				api.provisionerDaemonsEnabledMW,
				apiKeyMiddlewareOptional,
				httpmw.ExtractProvisionerDaemonAuthenticated(httpmw.ExtractProvisionerAuthConfig{
					DB:       api.Database,
					Optional: true,
					PSK:      api.ProvisionerDaemonPSK,
				}),
				// Either a user auth or provisioner auth is required
				// to move forward.
				httpmw.RequireAPIKeyOrProvisionerDaemonAuth(),
				httpmw.ExtractOrganizationParam(api.Database),
			)
			r.Get("/", api.provisionerDaemonServe)
		})
		r.Route("/templates/{template}/acl", func(r chi.Router) {
			r.Use(
				api.templateRBACEnabledMW,
				apiKeyMiddleware,
				httpmw.ExtractTemplateParam(api.Database),
			)
			r.Get("/available", api.templateAvailablePermissions)
			r.Get("/", api.templateACL)
			r.Patch("/", api.patchTemplateACL)
		})
		r.Route("/templates/{template}/prebuilds", func(r chi.Router) {
			r.Use(
				api.RequireFeatureMW(codersdk.FeatureWorkspacePrebuilds),
				apiKeyMiddleware,
				httpmw.ExtractTemplateParam(api.Database),
			)
			r.Post("/invalidate", api.postInvalidateTemplatePresets)
		})

		r.Route("/groups", func(r chi.Router) {
			r.Use(
				api.templateRBACEnabledMW,
				apiKeyMiddleware,
			)
			r.Get("/", api.groups)
			r.Route("/{group}", func(r chi.Router) {
				r.Use(
					httpmw.ExtractGroupParam(api.Database),
				)
				r.Get("/", api.group)
				r.Patch("/", api.patchGroup)
				r.Delete("/", api.deleteGroup)
				r.Get("/members", api.groupMembers)
				r.Route("/members/ai/spend", func(r chi.Router) {
					// AI cost controls are a paid feature (AI Governance).
					r.Use(
						api.RequireFeatureMW(codersdk.FeatureAIBridge),
					)
					r.Get("/", api.groupMembersAISpend)
				})
				r.Route("/ai/spend", func(r chi.Router) {
					// AI cost controls are a paid feature (AI Governance).
					r.Use(
						api.RequireFeatureMW(codersdk.FeatureAIBridge),
					)
					r.Get("/", api.groupAISpend)
				})
				r.Route("/ai/budget", func(r chi.Router) {
					// AI cost controls are a paid feature (AI Governance).
					r.Use(api.RequireFeatureMW(codersdk.FeatureAIBridge))
					r.Get("/", api.groupAIBudget)
					r.Put("/", api.upsertGroupAIBudget)
					r.Delete("/", api.deleteGroupAIBudget)
				})
			})
		})
		r.Route("/workspace-quota", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
			)
			r.Route("/{user}", func(r chi.Router) {
				r.Use(httpmw.ExtractUserParam(options.Database))
				r.Get("/", api.workspaceQuotaByUser)
			})
		})
		r.Route("/appearance", func(r chi.Router) {
			r.Group(func(r chi.Router) {
				r.Use(
					apiKeyMiddlewareOptional,
					httpmw.ExtractWorkspaceAgentAndLatestBuild(httpmw.ExtractWorkspaceAgentAndLatestBuildConfig{
						DB:       options.Database,
						Optional: true,
					}),
					httpmw.RequireAPIKeyOrWorkspaceAgent(),
				)
				r.Get("/", api.appearance)
			})
			r.Group(func(r chi.Router) {
				r.Use(
					apiKeyMiddleware,
				)
				r.Put("/", api.putAppearance)
			})
		})
		r.Route("/users/{user}/quiet-hours", func(r chi.Router) {
			r.Use(
				api.autostopRequirementEnabledMW,
				apiKeyMiddleware,
				httpmw.ExtractUserParam(options.Database),
			)

			r.Get("/", api.userQuietHoursSchedule)
			r.Put("/", api.putUserQuietHoursSchedule)
		})
		r.Route("/users/{user}/ai", func(r chi.Router) {
			// AI cost controls are a paid feature (AI Governance).
			r.Use(
				api.RequireFeatureMW(codersdk.FeatureAIBridge),
				apiKeyMiddleware,
				httpmw.ExtractUserParam(options.Database),
			)
			r.Route("/budget/override", func(r chi.Router) {
				r.Get("/", api.userAIBudgetOverride)
				r.Put("/", api.upsertUserAIBudgetOverride)
				r.Delete("/", api.deleteUserAIBudgetOverride)
			})
			r.Route("/spend", func(r chi.Router) {
				r.Get("/", api.userAISpendStatus)
				r.Get("/organizations", api.userOrganizationsAISpendStatus)
			})
		})
		r.Route("/prebuilds", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				api.RequireFeatureMW(codersdk.FeatureWorkspacePrebuilds),
			)
			r.Get("/settings", api.prebuildsSettings)
			r.Put("/settings", api.putPrebuildsSettings)
		})
		// The /notifications base route is mounted by the AGPL router, so we can't group it here.
		// Additionally, because we have a static route for /notifications/templates/system which conflicts
		// with the below route, we need to register this route without any mounts or groups to make both work.
		r.With(
			apiKeyMiddleware,
			httpmw.ExtractNotificationTemplateParam(options.Database),
		).Put("/notifications/templates/{notification_template}/method", api.updateNotificationTemplateMethod)

		r.Route("/workspaces/{workspace}/external-agent", func(r chi.Router) {
			r.Use(
				apiKeyMiddleware,
				httpmw.ExtractWorkspaceParam(options.Database),
				api.RequireFeatureMW(codersdk.FeatureWorkspaceExternalAgent),
			)
			r.Get("/{agent}/credentials", api.workspaceExternalAgentCredentials)
		})
	})

	var mountScimError error
	api.AGPL.RootHandler.Route("/scim", func(r chi.Router) {
		mountScimError = api.mountScimRoute(options, r)
	})
	if mountScimError != nil {
		return nil, xerrors.Errorf("mount scim routes: %w", mountScimError)
	}

	// The NATS pubsub, if enabled, used the Replica Manager for clustering. It's a layering violation if the pubsub
	// for the Replica Manager *is* the NATS pubsub, because then we have a dependency loop.
	if _, isNats := options.ReplicaSyncPubsub.(*nats.Pubsub); isNats {
		return nil, xerrors.Errorf("replica sync pubsub cannot be the NATS pubsub")
	}

	// We always want to run the replica manager even if we don't have DERP
	// enabled, since it's used to detect other coder servers for licensing,
	// and NATS clustering for HA pubsub.
	api.replicaManager, err = replicasync.New(ctx, options.Logger, options.Database, options.ReplicaSyncPubsub, &replicasync.Options{
		ID:           api.AGPL.ID,
		RelayAddress: options.DERPServerRelayAddress,
		// #nosec G115 - DERP region IDs are small and fit in int32
		RegionID:       int32(options.DERPServerRegionID),
		TLSConfig:      meshTLSConfig,
		UpdateInterval: options.ReplicaSyncUpdateInterval,
		ClusterHost:    options.ClusterHost,
	})
	if err != nil {
		return nil, xerrors.Errorf("initialize replica: %w", err)
	}
	replicaManagerPtr.Store(api.replicaManager)
	if api.DERPServer != nil {
		api.derpMesh = derpmesh.New(options.Logger.Named("derpmesh"), api.DERPServer, meshTLSConfig)
	}

	// Moon feature init. Proxyhealh is a go routine to periodically check
	// the health of all workspace proxies.
	api.ProxyHealth, err = proxyhealth.New(&proxyhealth.Options{
		Interval:   options.ProxyHealthInterval,
		DB:         api.Database,
		Logger:     options.Logger.Named("proxyhealth"),
		Client:     api.HTTPClient,
		Prometheus: api.PrometheusRegistry,
	})
	if err != nil {
		return nil, xerrors.Errorf("initialize proxy health: %w", err)
	}
	go api.ProxyHealth.Run(ctx)
	// Force the initial loading of the cache. Do this in a go routine in case
	// the calls to the workspace proxies hang and this takes some time.
	go api.forceWorkspaceProxyHealthUpdate(ctx)

	// Use proxy health to return the hostnames of every registered workspace
	// proxy.
	f := api.ProxyHealth.ProxyHosts
	api.AGPL.WorkspaceProxyHostsFn.Store(&f)

	// Wire this up to healthcheck.
	var fetchUpdater healthcheck.WorkspaceProxiesFetchUpdater = &workspaceProxiesFetchUpdater{
		fetchFunc:  api.fetchWorkspaceProxies,
		updateFunc: api.ProxyHealth.ForceUpdate,
	}
	api.AGPL.WorkspaceProxiesFetchUpdater.Store(&fetchUpdater)

	err = api.PrometheusRegistry.Register(api.licenseMetricsCollector)
	if err != nil {
		return nil, xerrors.Errorf("unable to register license metrics collector")
	}

	err = api.updateEntitlements(ctx)
	if err != nil {
		return nil, xerrors.Errorf("update entitlements: %w", err)
	}
	go api.runEntitlementsLoop(ctx)

	api.BoundaryUsageTracker = boundaryusage.NewTracker()
	// If there is no boundary usage nothing gets written to the database and
	// nothing gets reported in telemetry, so we launch this unconditionally.
	go api.BoundaryUsageTracker.StartFlushLoop(ctx, options.Logger.Named("boundary_usage_tracker"), options.Database, api.AGPL.ID)

	return api, nil
}

func replicaRelayHTTPClient(base *http.Client, tlsConfig *tls.Config) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}

	clone := *base
	var transport *http.Transport
	switch t := base.Transport.(type) {
	case *http.Transport:
		transport = t.Clone()
	default:
		if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
			transport = defaultTransport.Clone()
		} else {
			transport = &http.Transport{}
		}
	}
	transport.TLSClientConfig = tlsConfig
	clone.Transport = transport
	return &clone
}

type Options struct {
	*coderd.Options

	RBAC              bool
	AuditLogging      bool
	ConnectionLogging bool
	// Whether to block non-browser connections.
	BrowserOnly bool
	SCIMAPIKey  []byte
	// UseLegacySCIM opts into the legacy SCIM handler implementation
	// (imulab/go-scim based). This is provided for backward compatibility
	// during the transition to the new elimity-com/scim implementation.
	// It will be removed in a future release.
	UseLegacySCIM bool

	ExternalTokenEncryption []dbcrypt.Cipher

	// ReplicaManager detects and syncs multiple Coder replicas. When provided,
	// the API owns and closes it.
	ReplicaManager *replicasync.Manager

	// Used for high availability.
	ReplicaSyncUpdateInterval time.Duration
	ReplicaErrorGracePeriod   time.Duration
	DERPServerRelayAddress    string
	DERPServerRegionID        int

	// Used for user quiet hours schedules.
	DefaultQuietHoursSchedule string // cron schedule, if empty user quiet hours schedules are disabled

	EntitlementsUpdateInterval time.Duration
	ProxyHealthInterval        time.Duration
	LicenseKeys                map[string]ed25519.PublicKey

	// optional pre-shared key for authentication of external provisioner daemons
	ProvisionerDaemonPSK string

	CheckInactiveUsersCancelFunc func()
}

type API struct {
	AGPL *coderd.API
	*Options

	trialer *trialer.Trialer

	// ctx is canceled immediately on shutdown, it can be used to abort
	// interruptible tasks.
	ctx    context.Context
	cancel context.CancelFunc

	// Detects multiple Coder replicas running at the same time.
	replicaManager *replicasync.Manager
	// Meshes DERP connections from multiple replicas.
	derpMesh *derpmesh.Mesh
	// ProxyHealth checks the reachability of all workspace proxies.
	ProxyHealth *proxyhealth.ProxyHealth

	provisionerDaemonAuth *provisionerDaemonAuth

	licenseMetricsCollector *license.MetricsCollector
	tailnetService          *tailnet.ClientService

	aibridgeproxydHandler http.Handler
	aiSeatTracker         *aiseats.SeatTracker

	// quotaLocks, quotaSlots and quotaMetrics are shared by every quota
	// committer, which is rebuilt when entitlements change.
	quotaLocks   *quotaLocks
	quotaSlots   *quotaCommitSlots
	quotaMetrics *quotaCommitMetrics
}

// writeEntitlementWarningsHeader writes the entitlement warnings to the response header
// for all authenticated users with roles. If there are no warnings, this header will not be written.
//
// This header is used by the CLI to display warnings to the user without having
// to make additional requests!
func (api *API) writeEntitlementWarningsHeader(a rbac.Subject, header http.Header) {
	err := api.AGPL.HTTPAuth.Authorizer.Authorize(api.ctx, a, policy.ActionRead, rbac.ResourceDeploymentConfig)
	if err != nil {
		return
	}
	api.Entitlements.WriteEntitlementWarningHeaders(header)
}

func (api *API) Close() error {
	// Replica manager should be closed first. This is because the replica
	// manager updates the replica's table in the database when it closes.
	// This tells other Coderds that it is now offline.
	if api.replicaManager != nil {
		_ = api.replicaManager.Close()
	}
	api.cancel()
	if api.derpMesh != nil {
		_ = api.derpMesh.Close()
	}

	if api.CheckInactiveUsersCancelFunc != nil {
		api.CheckInactiveUsersCancelFunc()
	}

	// Close the connection logger to flush any remaining batched
	// entries before shutting down the database connection.
	if cl, ok := api.ConnectionLogger.(io.Closer); ok {
		_ = cl.Close()
	}

	return api.AGPL.Close()
}

func (api *API) updateEntitlements(ctx context.Context) error {
	return api.Entitlements.Update(ctx, func(ctx context.Context) (codersdk.Entitlements, error) {
		replicas := api.replicaManager.AllPrimary()
		agedReplicas := make([]database.Replica, 0, len(replicas))
		for _, replica := range replicas {
			// If a replica is less than the update interval old, we don't
			// want to display a warning. In the open-source version of Coder,
			// Kubernetes Pods will start up before shutting down the other,
			// and we don't want to display a warning in that case.
			//
			// Only display warnings for long-lived replicas!
			if dbtime.Now().Sub(replica.StartedAt) < api.ReplicaErrorGracePeriod {
				continue
			}
			agedReplicas = append(agedReplicas, replica)
		}

		reloadedEntitlements, err := license.Entitlements(
			ctx, api.Logger, api.Database,
			len(agedReplicas), len(api.ExternalAuthConfigs), api.LicenseKeys, map[codersdk.FeatureName]bool{
				codersdk.FeatureAuditLog:                   api.AuditLogging,
				codersdk.FeatureConnectionLog:              api.ConnectionLogging,
				codersdk.FeatureBrowserOnly:                api.BrowserOnly,
				codersdk.FeatureSCIM:                       len(api.SCIMAPIKey) != 0,
				codersdk.FeatureMultipleExternalAuth:       len(api.ExternalAuthConfigs) > 1,
				codersdk.FeatureTemplateRBAC:               api.RBAC,
				codersdk.FeatureExternalTokenEncryption:    len(api.ExternalTokenEncryption) > 0,
				codersdk.FeatureExternalProvisionerDaemons: true,
				codersdk.FeatureAdvancedTemplateScheduling: true,
				codersdk.FeatureWorkspaceProxy:             true,
				codersdk.FeatureUserRoleManagement:         true,
				codersdk.FeatureAccessControl:              true,
				codersdk.FeatureControlSharedPorts:         true,
				codersdk.FeatureAIBridge:                   api.DeploymentValues.AI.BridgeConfig.Enabled.Value(),
			},
			api.AGPL.HTTPAuth.Authorizer,
			api.AGPL.Experiments,
		)
		if err != nil {
			return codersdk.Entitlements{}, err
		}

		if reloadedEntitlements.RequireTelemetry && !api.DeploymentValues.Telemetry.Enable.Value() {
			api.Logger.Error(ctx, "license requires telemetry enabled")
			return codersdk.Entitlements{}, entitlements.ErrLicenseRequiresTelemetry
		}

		featureChanged := func(featureName codersdk.FeatureName) (initial, changed, enabled bool) {
			return api.Entitlements.FeatureChanged(featureName, reloadedEntitlements.Features[featureName])
		}

		shouldUpdate := func(initial, changed, enabled bool) bool {
			// Avoid an initial tick on startup unless the feature is enabled.
			return changed || (initial && enabled)
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureAuditLog); shouldUpdate(initial, changed, enabled) {
			auditor := agplaudit.NewNop()
			if enabled {
				auditor = api.AGPL.Options.Auditor
			}
			api.AGPL.Auditor.Store(&auditor)
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureConnectionLog); shouldUpdate(initial, changed, enabled) {
			connectionLogger := agplconnectionlog.NewNop()
			if enabled {
				connectionLogger = api.AGPL.Options.ConnectionLogger
			}
			api.AGPL.ConnectionLogger.Store(&connectionLogger)
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureBrowserOnly); shouldUpdate(initial, changed, enabled) {
			var handler func(rw http.ResponseWriter) bool
			if enabled {
				handler = api.shouldBlockNonBrowserConnections
			}
			api.AGPL.WorkspaceClientCoordinateOverride.Store(&handler)
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureTemplateRBAC); shouldUpdate(initial, changed, enabled) {
			if enabled {
				qcPtr := proto.QuotaCommitter(api.newQuotaCommitter())
				api.AGPL.QuotaCommitter.Store(&qcPtr)
			} else {
				api.AGPL.QuotaCommitter.Store(nil)
			}
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureAdvancedTemplateScheduling); shouldUpdate(initial, changed, enabled) {
			if enabled {
				templateStore := schedule.NewEnterpriseTemplateScheduleStore(api.AGPL.UserQuietHoursScheduleStore, api.NotificationsEnqueuer, api.Logger.Named("template.schedule-store"), api.Clock)
				templateStoreInterface := agplschedule.TemplateScheduleStore(templateStore)
				api.AGPL.TemplateScheduleStore.Store(&templateStoreInterface)

				if api.DefaultQuietHoursSchedule == "" {
					api.Logger.Warn(ctx, "template autostop requirement will default to UTC midnight as the default user quiet hours schedule. Set a custom default quiet hours schedule using CODER_QUIET_HOURS_DEFAULT_SCHEDULE to avoid this warning")
					api.DefaultQuietHoursSchedule = "CRON_TZ=UTC 0 0 * * *"
				}
				quietHoursStore, err := schedule.NewEnterpriseUserQuietHoursScheduleStore(api.DefaultQuietHoursSchedule, api.DeploymentValues.UserQuietHoursSchedule.AllowUserCustom.Value())
				if err != nil {
					api.Logger.Error(ctx, "unable to set up enterprise user quiet hours schedule store, template autostop requirements will not be applied to workspace builds", slog.Error(err))
				} else {
					api.AGPL.UserQuietHoursScheduleStore.Store(&quietHoursStore)
				}
			} else {
				templateStore := agplschedule.NewAGPLTemplateScheduleStore()
				api.AGPL.TemplateScheduleStore.Store(&templateStore)
				quietHoursStore := agplschedule.NewAGPLUserQuietHoursScheduleStore()
				api.AGPL.UserQuietHoursScheduleStore.Store(&quietHoursStore)
			}
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureHighAvailability); shouldUpdate(initial, changed, enabled) {
			var coordinator agpltailnet.Coordinator
			if enabled {
				haCoordinator, err := tailnet.NewPGCoord(api.ctx, api.Logger, api.Pubsub, api.Database)
				if err != nil {
					api.Logger.Error(ctx, "unable to set up high availability coordinator", slog.Error(err))
					// If we try to setup the HA coordinator and it fails, nothing
					// is actually changing.
				} else {
					coordinator = haCoordinator
				}

				if natsPubsub, ok := api.Pubsub.(*nats.Pubsub); ok {
					// Swap the real nats_ca CA cache and the replica peer fetcher
					// in so the first route handshake can negotiate mTLS.
					natsPubsub.SetCACache(api.AGPL.NATSCACache)
					natsPubsub.SetPeerFetcher(api.replicaManager)
					api.replicaManager.SetCallback("nats", natsPubsub.RefreshPeers)
				}

				api.replicaManager.SetCallback("derp", func() {
					// Only update DERP mesh if the built-in server is enabled.
					if api.DeploymentValues.DERP.Server.Enable {
						addresses := make([]string, 0)
						for _, replica := range api.replicaManager.DERPReplicasThisRegion() {
							// Don't add replicas with an empty relay address.
							if replica.RelayAddress == "" {
								continue
							}
							addresses = append(addresses, replica.RelayAddress)
						}
						api.derpMesh.SetAddresses(addresses, false)
					}
					_ = api.updateEntitlements(api.ctx)
				})
			} else {
				coordinator = agpltailnet.NewCoordinator(api.Logger)
				if api.DeploymentValues.DERP.Server.Enable {
					api.derpMesh.SetAddresses([]string{}, false)
				}
				api.replicaManager.SetCallback("derp", func() {
					// If the amount of replicas change, so should our entitlements.
					// This is to display a warning in the UI if the user is unlicensed.
					_ = api.updateEntitlements(api.ctx)
				})

				if natsPubsub, ok := api.Pubsub.(*nats.Pubsub); ok {
					natsPubsub.SetPeerFetcher(nats.NopPeerFetcher{})
					// Revert to the noop CA cache: new route handshakes can no
					// longer mint a leaf, so the cluster mesh stops forming.
					natsPubsub.SetCACache(cryptokeys.NoopSigningKeycache{})
					api.replicaManager.SetCallback("nats", nil)
				}
			}

			// Recheck changed in case the HA coordinator failed to set up.
			if coordinator != nil {
				oldCoordinator := *api.AGPL.TailnetCoordinator.Swap(&coordinator)
				err := oldCoordinator.Close()
				if err != nil {
					api.Logger.Error(ctx, "close old tailnet coordinator", slog.Error(err))
				}
			}
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureWorkspaceProxy); shouldUpdate(initial, changed, enabled) {
			if enabled {
				fn := derpMapper(api.Logger, api.ProxyHealth)
				api.AGPL.DERPMapper.Store(&fn)
			} else {
				api.AGPL.DERPMapper.Store(nil)
			}
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureAccessControl); shouldUpdate(initial, changed, enabled) {
			var acs agpldbauthz.AccessControlStore = agpldbauthz.AGPLTemplateAccessControlStore{}
			if enabled {
				acs = dbauthz.EnterpriseTemplateAccessControlStore{}
			}
			api.AGPL.AccessControlStore.Store(&acs)
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureAppearance); shouldUpdate(initial, changed, enabled) {
			if enabled {
				f := newAppearanceFetcher(
					api.Database,
					api.DeploymentValues.Support.Links.Value,
					api.DeploymentValues.DocsURL.String(),
					buildinfo.Version(),
				)
				api.AGPL.AppearanceFetcher.Store(&f)
			} else {
				f := appearance.NewDefaultFetcher(api.Database, api.DeploymentValues.DocsURL.String())
				api.AGPL.AppearanceFetcher.Store(&f)
			}
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureControlSharedPorts); shouldUpdate(initial, changed, enabled) {
			ps := agplportsharing.DefaultPortSharer
			if enabled {
				ps = portsharing.NewEnterprisePortSharer()
			}
			api.AGPL.PortSharer.Store(&ps)
		}

		if initial, changed, enabled := featureChanged(codersdk.FeatureWorkspacePrebuilds); shouldUpdate(initial, changed, enabled) {
			// Stop the old reconciler first to unregister its metrics before
			// creating a new one. This prevents duplicate metric registration panics.
			if current := api.AGPL.PrebuildsReconciler.Load(); current != nil {
				stopCtx, giveUp := context.WithTimeoutCause(context.Background(), time.Second*30, xerrors.New("gave up waiting for reconciler to stop"))
				defer giveUp()
				(*current).Stop(stopCtx, xerrors.New("entitlements change"))
			}

			reconciler, claimer := api.setupPrebuilds(enabled)
			api.AGPL.PrebuildsReconciler.Store(&reconciler)
			// TODO: Should this context be the api.ctx context? To cancel when
			// 	the API (and entire app) is closed via shutdown?
			pproflabel.Go(context.Background(), pproflabel.Service(pproflabel.ServicePrebuildReconciler), reconciler.Run)

			api.AGPL.PrebuildsClaimer.Store(&claimer)
		}

		// External token encryption is soft-enforced
		featureExternalTokenEncryption := reloadedEntitlements.Features[codersdk.FeatureExternalTokenEncryption]
		featureExternalTokenEncryption.Enabled = len(api.ExternalTokenEncryption) > 0
		if featureExternalTokenEncryption.Enabled && featureExternalTokenEncryption.Entitlement != codersdk.EntitlementEntitled {
			msg := fmt.Sprintf("%s is enabled (due to setting external token encryption keys) but your license is not entitled to this feature.", codersdk.FeatureExternalTokenEncryption.Humanize())
			api.Logger.Warn(ctx, msg)
			reloadedEntitlements.Warnings = append(reloadedEntitlements.Warnings, msg)
		}
		reloadedEntitlements.Features[codersdk.FeatureExternalTokenEncryption] = featureExternalTokenEncryption

		// Always use the enterprise usage checker
		var checker wsbuilder.UsageChecker = api
		api.AGPL.BuildUsageChecker.Store(&checker)

		return reloadedEntitlements, nil
	})
}

var _ wsbuilder.UsageChecker = &API{}

func (api *API) CheckBuildUsage(
	_ context.Context,
	_ database.Store,
	templateVersion *database.TemplateVersion,
	transition database.WorkspaceTransition,
) (wsbuilder.UsageCheckResponse, error) {
	// External-agent templates require an entitlement for start builds.
	if transition == database.WorkspaceTransitionStart &&
		templateVersion.HasExternalAgent.Valid && templateVersion.HasExternalAgent.Bool {
		feature, ok := api.Entitlements.Feature(codersdk.FeatureWorkspaceExternalAgent)
		if !ok || !feature.Enabled {
			return wsbuilder.UsageCheckResponse{
				Permitted: false,
				Message:   "You have a template which uses external agents but your license is not entitled to this feature. You will be unable to create new workspaces from these templates.",
			}, nil
		}
	}

	return wsbuilder.UsageCheckResponse{Permitted: true}, nil
}

// getProxyDERPStartingRegionID returns the starting region ID that should be
// used for workspace proxies. A proxy's actual region ID is the return value
// from this function + it's RegionID field.
//
// Two ints are returned, the first is the starting region ID for proxies, and
// the second is the maximum region ID that already exists in the DERP map.
func getProxyDERPStartingRegionID(derpMap *tailcfg.DERPMap) (sID int64, mID int64) {
	var maxRegionID int64
	for _, region := range derpMap.Regions {
		rid := int64(region.RegionID)
		if rid > maxRegionID {
			maxRegionID = rid
		}
	}
	if maxRegionID < 0 {
		maxRegionID = 0
	}

	// Round to the nearest 10,000 with a sufficient buffer of at least 2,000.
	// The buffer allows for future "fixed" regions to be added to the base DERP
	// map without conflicting with proxy region IDs (standard DERP maps usually
	// use incrementing IDs for new regions).
	//
	// Example:
	//  maxRegionID = -2_000 -> startingRegionID = 10_000
	//  maxRegionID = 8_000 -> startingRegionID = 10_000
	//  maxRegionID = 8_500 -> startingRegionID = 20_000
	//  maxRegionID = 12_000 -> startingRegionID = 20_000
	//  maxRegionID = 20_000 -> startingRegionID = 30_000
	const roundStartingRegionID = 10_000
	const startingRegionIDBuffer = 2_000
	// Add the buffer first.
	startingRegionID := maxRegionID + startingRegionIDBuffer
	// Round UP to the nearest 10,000. Go's math.Ceil rounds up to the nearest
	// integer, so we need to divide by 10,000 first and then multiply by
	// 10,000.
	startingRegionID = int64(math.Ceil(float64(startingRegionID)/roundStartingRegionID) * roundStartingRegionID)
	// This should never be hit but it's here just in case.
	if startingRegionID < roundStartingRegionID {
		startingRegionID = roundStartingRegionID
	}

	return startingRegionID, maxRegionID
}

var (
	lastDerpConflictMutex sync.Mutex
	lastDerpConflictLog   time.Time
)

func derpMapper(logger slog.Logger, proxyHealth *proxyhealth.ProxyHealth) func(*tailcfg.DERPMap) *tailcfg.DERPMap {
	return func(derpMap *tailcfg.DERPMap) *tailcfg.DERPMap {
		derpMap = derpMap.Clone()

		// Find the starting region ID that we'll use for proxies. This must be
		// deterministic based on the derp map.
		startingRegionID, largestRegionID := getProxyDERPStartingRegionID(derpMap)
		if largestRegionID >= 1<<32 {
			// Enforce an upper bound on the region ID. This shouldn't be hit in
			// practice, but it's a good sanity check.
			lastDerpConflictMutex.Lock()
			shouldLog := lastDerpConflictLog.IsZero() || time.Since(lastDerpConflictLog) > time.Minute
			if shouldLog {
				lastDerpConflictLog = time.Now()
			}
			lastDerpConflictMutex.Unlock()
			if shouldLog {
				logger.Warn(
					context.Background(),
					"existing DERP region IDs are too large, proxy region IDs will not be populated in the derp map. Please ensure that all DERP region IDs are less than 2^32",
					slog.F("largest_region_id", largestRegionID),
					slog.F("max_region_id", int64(1<<32-1)),
				)
				return derpMap
			}
		}

		// Add all healthy proxies to the DERP map.
		statusMap := proxyHealth.HealthStatus()
	statusLoop:
		for _, status := range statusMap {
			if status.Status != proxyhealth.Healthy || !status.Proxy.DerpEnabled {
				// Only add healthy proxies with DERP enabled to the DERP map.
				continue
			}

			u, err := url.Parse(status.Proxy.Url)
			if err != nil {
				// Not really any need to log, the proxy should be unreachable
				// anyways and filtered out by the above condition.
				continue
			}
			port := u.Port()
			if port == "" {
				port = "80"
				if u.Scheme == "https" {
					port = "443"
				}
			}
			portInt, err := strconv.Atoi(port)
			if err != nil {
				// Not really any need to log, the proxy should be unreachable
				// anyways and filtered out by the above condition.
				continue
			}

			// Sanity check that the region ID and code is unique.
			//
			// This should be impossible to hit as the IDs are enforced to be
			// unique by the database and the computed ID is greater than any
			// existing ID in the DERP map.
			regionID := int(startingRegionID) + int(status.Proxy.RegionID)
			regionCode := fmt.Sprintf("coder_%s", strings.ToLower(status.Proxy.Name))
			regionName := status.Proxy.DisplayName
			if regionName == "" {
				regionName = status.Proxy.Name
			}
			for _, r := range derpMap.Regions {
				if r.RegionID == regionID || r.RegionCode == regionCode {
					// Log a warning if we haven't logged one in the last
					// minute.
					lastDerpConflictMutex.Lock()
					shouldLog := lastDerpConflictLog.IsZero() || time.Since(lastDerpConflictLog) > time.Minute
					if shouldLog {
						lastDerpConflictLog = time.Now()
					}
					lastDerpConflictMutex.Unlock()
					if shouldLog {
						logger.Warn(context.Background(),
							"proxy region ID or code conflict, ignoring workspace proxy for DERP map",
							slog.F("proxy_id", status.Proxy.ID),
							slog.F("proxy_name", status.Proxy.Name),
							slog.F("proxy_display_name", status.Proxy.DisplayName),
							slog.F("proxy_url", status.Proxy.Url),
							slog.F("proxy_region_id", status.Proxy.RegionID),
							slog.F("proxy_computed_region_id", regionID),
							slog.F("proxy_computed_region_code", regionCode),
						)
					}

					continue statusLoop
				}
			}

			derpMap.Regions[regionID] = &tailcfg.DERPRegion{
				// EmbeddedRelay ONLY applies to the primary.
				EmbeddedRelay: false,
				RegionID:      regionID,
				RegionCode:    regionCode,
				RegionName:    regionName,
				Nodes: []*tailcfg.DERPNode{
					{
						Name:      fmt.Sprintf("%da", regionID),
						RegionID:  regionID,
						HostName:  u.Hostname(),
						DERPPort:  portInt,
						STUNPort:  -1,
						ForceHTTP: u.Scheme == "http",
					},
				},
			}
		}

		return derpMap
	}
}

// @Summary Get entitlements
// @Description Returns the features the deployment's licenses enable, with each feature's entitlement, whether it's enabled, its limit, and its current usage.
// @Description It also returns license warnings and errors, whether the deployment has a license or a trial license, whether telemetry is required, and when the entitlements were last refreshed.
// @Description The dashboard reads it to decide which features to turn on.
// @Description Doesn't require a session token.
// @ID get-entitlements
// @Produce json
// @Tags Enterprise
// @Success 200 {object} codersdk.Entitlements
// @Router /api/v2/entitlements [get]
func (api *API) serveEntitlements(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	httpapi.Write(ctx, rw, http.StatusOK, api.Entitlements.AsJSON())
}

func (api *API) runEntitlementsLoop(ctx context.Context) {
	eb := backoff.NewExponentialBackOff()
	eb.MaxElapsedTime = 0 // retry indefinitely
	b := backoff.WithContext(eb, ctx)
	updates := make(chan struct{}, 1)
	subscribed := false

	defer func() {
		// If this function ends, it means the context was canceled and this
		// coderd is shutting down. In this case, post a pubsub message to
		// tell other coderd's to resync their entitlements. This is required to
		// make sure things like replica counts are updated in the UI.
		// Ignore the error, as this is just a best effort. If it fails,
		// the system will eventually recover as replicas timeout
		// if their heartbeats stop. The best effort just tries to update the
		// UI faster if it succeeds.
		// Postgres pubsub; see PubsubEventLicenses.
		_ = api.ReplicaSyncPubsub.Publish(PubsubEventLicenses, []byte("going away"))
	}()
	for {
		select {
		case <-ctx.Done():
			return
		default:
			// pass
		}
		if !subscribed {
			// Postgres pubsub; see PubsubEventLicenses. ReplicaSyncPubsub is
			// always set in enterprise startup (replicasync.New requires it when
			// the API is constructed), so it is safe to use directly here.
			cancel, err := api.ReplicaSyncPubsub.Subscribe(PubsubEventLicenses, func(_ context.Context, _ []byte) {
				// don't block.  If the channel is full, drop the event, as there is a resync
				// scheduled already.
				select {
				case updates <- struct{}{}:
					// pass
				default:
					// pass
				}
			})
			if err != nil {
				api.Logger.Warn(ctx, "failed to subscribe to license updates", slog.Error(err))
				select {
				case <-ctx.Done():
					return
				case <-time.After(b.NextBackOff()):
				}
				continue
			}
			// nolint: revive
			defer cancel()
			subscribed = true
			api.Logger.Debug(ctx, "successfully subscribed to pubsub")
		}

		api.Logger.Debug(ctx, "syncing licensed entitlements")
		err := api.updateEntitlements(ctx)
		if err != nil {
			api.Logger.Warn(ctx, "failed to get feature entitlements", slog.Error(err))
			time.Sleep(b.NextBackOff())
			continue
		}
		b.Reset()
		api.Logger.Debug(ctx, "synced licensed entitlements")

		select {
		case <-ctx.Done():
			return
		case <-time.After(api.EntitlementsUpdateInterval):
			continue
		case <-updates:
			api.Logger.Debug(ctx, "got pubsub update")
			continue
		}
	}
}

func (api *API) Authorize(r *http.Request, action policy.Action, object rbac.Objecter) bool {
	return api.AGPL.HTTPAuth.Authorize(r, action, object)
}

// nolint:revive // featureEnabled is a legit control flag.
func (api *API) setupPrebuilds(featureEnabled bool) (agplprebuilds.ReconciliationOrchestrator, agplprebuilds.Claimer) {
	if !featureEnabled {
		api.Logger.Warn(context.Background(), "prebuilds not enabled; ensure you have a premium license",
			slog.F("feature_enabled", featureEnabled))

		return agplprebuilds.DefaultReconciler, agplprebuilds.DefaultClaimer
	}

	reconciler := prebuilds.NewStoreReconciler(
		api.Database,
		api.Pubsub,
		api.AGPL.FileCache,
		api.DeploymentValues.Prebuilds,
		api.Logger.Named("prebuilds"),
		quartz.NewReal(),
		api.PrometheusRegistry,
		api.NotificationsEnqueuer,
		api.AGPL.BuildUsageChecker,
		api.TracerProvider,
		int(api.DeploymentValues.PostgresConnMaxOpen.Value()),
		api.AGPL.WorkspaceBuilderMetrics,
	)
	return reconciler, prebuilds.NewEnterpriseClaimer()
}
