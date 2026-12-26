package coderd

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

// registerChatAPIRoutes mounts the chat API surface on r, the /api/v2 root
// router.
func (api *API) registerChatAPIRoutes(r chi.Router, apiKeyMiddleware func(http.Handler) http.Handler) {
	// Signed URL tokens authenticate downloads, so the route stays
	// outside the API key middleware.
	r.Group(func(r chi.Router) {
		r.Use(httpmw.RateLimit(api.FilesRateLimit, time.Minute))
		r.Get("/chats/files/{file}/download", api.downloadChatFile)
	})
	r.Route("/chats", func(r chi.Router) {
		r.Use(apiKeyMiddleware)
		// Reserve unmounted segments so they return 404 instead of
		// falling into the {chat} wildcard and failing UUID parsing
		// with a 400.
		for _, segment := range []string{"/model-configs", "/projects"} {
			r.Route(segment, func(r chi.Router) {
				r.NotFound(func(rw http.ResponseWriter, _ *http.Request) {
					httpapi.RouteNotFound(rw)
				})
			})
		}
		r.Get("/by-workspace", api.chatsByWorkspace)
		r.Get("/", api.listChats)
		r.Post("/", api.postChats)
		r.Get("/watch", api.watchChats)
		r.Route("/files", func(r chi.Router) {
			r.Use(httpmw.RateLimit(api.FilesRateLimit, time.Minute))
			r.Post("/", api.postChatFile)
			r.Post("/{file}/download-url", api.postChatFileDownloadURL)
			r.Get("/{file}", api.chatFileByID)
		})
		r.Route("/config", func(r chi.Router) {
			r.Get("/system-prompt", api.getChatSystemPrompt)
			r.Put("/system-prompt", api.putChatSystemPrompt)
			r.Get("/plan-mode-instructions", api.getChatPlanModeInstructions)
			r.Put("/plan-mode-instructions", api.putChatPlanModeInstructions)
			r.Get("/personal-model-overrides", api.getChatPersonalModelOverridesAdminSettings)
			r.Put("/personal-model-overrides", api.putChatPersonalModelOverridesAdminSettings)
			r.Get("/debug-logging", api.getChatDebugLogging)
			r.Put("/debug-logging", api.putChatDebugLogging)
			r.Get("/user-debug-logging", api.getUserChatDebugLogging)
			r.Put("/user-debug-logging", api.putUserChatDebugLogging)
			r.Get("/user-prompt", api.getUserChatCustomPrompt)
			r.Put("/user-prompt", api.putUserChatCustomPrompt)
			r.Get("/user-compaction-thresholds", api.getUserChatCompactionThresholds)
			r.Put("/user-compaction-thresholds/{modelConfig}", api.putUserChatCompactionThreshold)
			r.Delete("/user-compaction-thresholds/{modelConfig}", api.deleteUserChatCompactionThreshold)
			r.Get("/workspace-ttl", api.getChatWorkspaceTTL)
			r.Put("/workspace-ttl", api.putChatWorkspaceTTL)
			r.Get("/retention-days", api.getChatRetentionDays)
			r.Put("/retention-days", api.putChatRetentionDays)
			r.Get("/debug-retention-days", api.getChatDebugRetentionDays)
			r.Put("/debug-retention-days", api.putChatDebugRetentionDays)
			r.Get("/auto-archive-days", api.getChatAutoArchiveDays)
			r.Put("/auto-archive-days", api.putChatAutoArchiveDays)
			r.Get("/advisor", api.getChatAdvisorConfig)
			r.Put("/advisor", api.putChatAdvisorConfig)
		})
		r.Route("/{chat}", func(r chi.Router) {
			r.Use(httpmw.ExtractChatParam(api.Database))
			r.Route("/acl", func(r chi.Router) {
				r.Get("/", api.getChatACL)
				r.Patch("/", api.patchChatACL)
			})
			r.Get("/", api.getChat)
			r.Patch("/", api.patchChat)
			r.Get("/cost", api.getChatCost)
			r.Get("/messages", api.getChatMessages)
			r.Post("/messages", api.postChatMessages)
			r.Patch("/messages/{message}", api.patchChatMessage)
			r.Get("/prompts", api.getChatUserPrompts)
			r.Get("/attachments", api.getChatAttachments)
			r.Post("/interrupt", api.postChatInterrupt)
			r.Route("/template-draft", func(r chi.Router) {
				r.Use(httpmw.RequireExperiment(api.Experiments, codersdk.ExperimentAITemplateWriting))
				r.Get("/", api.chatTemplateDraft)
				r.Get("/files", api.templateDraftFiles)
				r.Patch("/files", api.patchTemplateDraftFiles)
				r.Put("/proposal", api.putTemplateDraftProposal)
				r.Get("/proposal", api.templateDraftProposal)
				r.Post("/proposal/accept", api.postTemplateDraftProposalAccept)
				r.Post("/proposal/reject", api.postTemplateDraftProposalReject)
				r.Post("/checks", api.postTemplateDraftCheck)
				r.Get("/checks/{check}", api.templateDraftCheck)
				r.Post("/publish", api.postTemplateDraftPublish)
			})
			r.Post("/compact", api.compactChat)
			r.Post("/clear", api.clearChat)
			r.Post("/reconcile-invalid", api.reconcileInvalidChatState)
			r.Post("/tool-results", api.postChatToolResults)
			r.Post("/title/propose", api.proposeChatTitle)
			r.Get("/diff", api.getChatDiffContents)
			r.Get("/diff/local-file", api.getChatDiffLocalFile)
			r.With(
				httpmw.RateLimitPerCaller(api.FilesRateLimit, time.Minute),
				api.chatWorkspaceUploadMiddleware,
			).Post("/workspace-files", api.postChatWorkspaceFile)
			r.Put("/context", api.refreshChatContext)
			r.Route("/queue/{queuedMessage}", func(r chi.Router) {
				r.Patch("/", api.patchChatQueuedMessage)
				r.Delete("/", api.deleteChatQueuedMessage)
				r.Post("/promote", api.promoteChatQueuedMessage)
			})
			r.Route("/stream", func(r chi.Router) {
				r.Get("/", api.streamChat)
				r.Get("/parts", api.streamChatParts)
				r.Get("/git", api.watchChatGit)
			})
		})
	})
}

// registerExperimentalChatRoutes mounts the chat routes that were not
// promoted to /api/v2 on r, the /api/experimental root router.
func (api *API) registerExperimentalChatRoutes(r chi.Router, apiKeyMiddleware func(http.Handler) http.Handler) {
	// MCP servers sign each delivery with the subscription's secret, so the
	// route stays outside the API key middleware.
	r.Post("/chats/automations/{automation}/mcp-events", api.postChatAutomationMCPEvents)
	r.Route("/chats", func(r chi.Router) {
		r.Use(apiKeyMiddleware)
		r.Get("/projects", api.listChatProjects)
		r.Get("/projects/summaries", api.listChatProjectSummaries)
		r.Put("/projects/pins/order", api.putChatProjectPinOrder)
		// Reserve the promoted /config segment so it returns 404 instead
		// of falling into the {chat} wildcard and failing UUID parsing
		// with a 400.
		r.Route("/config", func(r chi.Router) {
			r.NotFound(func(rw http.ResponseWriter, _ *http.Request) {
				httpapi.RouteNotFound(rw)
			})
		})
		r.Route("/{chat}", func(r chi.Router) {
			r.Use(httpmw.ExtractChatParam(api.Database))
			r.Get("/stream/desktop", api.watchChatDesktop)
			r.Route("/debug", func(r chi.Router) {
				r.Get("/runs", api.getChatDebugRuns)
				r.Get("/runs/{debugRun}", api.getChatDebugRun)
			})
		})
	})
}

// registerExperimentalOrganizationChatRoutes mounts the organization-scoped
// chat routes that were not promoted to /api/v2; r must already extract the
// organization parameter.
func (api *API) registerExperimentalOrganizationChatRoutes(r chi.Router) {
	r.Route("/chats/automations", func(r chi.Router) {
		r.Use(api.requireChatAutomationsExperiment)
		r.Get("/", api.listChatAutomations)
		r.Post("/", api.postChatAutomation)
		r.Route("/{automation}", func(r chi.Router) {
			r.Get("/", api.getChatAutomation)
			r.Patch("/", api.patchChatAutomation)
			r.Delete("/", api.deleteChatAutomation)
			r.Post("/runs", api.postChatAutomationRun)
		})
	})
	r.Route("/chats/projects", func(r chi.Router) {
		r.Post("/", api.postChatProject)
		r.Route("/{project}", func(r chi.Router) {
			r.Use(httpmw.ExtractChatProjectParam(api.Database))
			r.Get("/", api.getChatProject)
			r.Patch("/", api.patchChatProject)
			r.Delete("/", api.deleteChatProject)
			r.Put("/pin", api.putChatProjectPin)
			r.Delete("/pin", api.deleteChatProjectPin)
			r.Route("/acl", func(r chi.Router) {
				r.Use(httpmw.RequireExperimentWithDevBypass(api.Experiments, codersdk.ExperimentChatProjectSharing))
				r.Get("/", api.getChatProjectACL)
				r.Patch("/", api.patchChatProjectACL)
			})
			r.Route("/templates/{template}", func(r chi.Router) {
				r.Put("/", api.putChatProjectTemplate)
				r.Delete("/", api.deleteChatProjectTemplate)
			})
			r.Route("/instructions", func(r chi.Router) {
				r.Get("/", api.getChatProjectInstructions)
				r.Put("/", api.putChatProjectInstructions)
				r.Delete("/", api.deleteChatProjectInstructions)
			})
			r.Route("/skills", func(r chi.Router) {
				r.Get("/", api.listChatProjectSkills)
				r.Post("/", api.postChatProjectSkill)
				r.Route("/{skillName}", func(r chi.Router) {
					r.Get("/", api.getChatProjectSkill)
					r.Patch("/", api.patchChatProjectSkill)
					r.Delete("/", api.deleteChatProjectSkill)
				})
			})
			r.Route("/memories", func(r chi.Router) {
				r.Get("/", api.listChatProjectMemories)
				r.Post("/", api.postChatProjectMemory)
				r.Route("/{memory}", func(r chi.Router) {
					r.Use(httpmw.ExtractChatProjectMemoryParam(api.Database))
					r.Get("/", api.getChatProjectMemory)
					r.Delete("/", api.deleteChatProjectMemory)
				})
			})
		})
	})
}

func (api *API) registerUserAIProviderKeyRoutes(r chi.Router) {
	r.Get("/", api.listUserAIProviderKeyConfigs)
	r.Route("/{aiProvider}", func(r chi.Router) {
		r.Put("/", api.upsertUserAIProviderKey)
		r.Delete("/", api.deleteUserAIProviderKey)
	})
}

// registerOrganizationChatRoutes mounts the organization-scoped chat and
// MCP server configuration routes; r must already extract the
// organization parameter.
func (api *API) registerOrganizationChatRoutes(r chi.Router) {
	r.Route("/mcp-servers", func(r chi.Router) {
		r.Get("/", api.listMCPServerConfigs)
		r.Post("/", api.createMCPServerConfig)
		r.Route("/{mcpserverconfig}", func(r chi.Router) {
			r.With(httpmw.ExtractMCPServerConfigParam(api.Database, api.HTTPAuth.Authorize,
				policy.ActionRead, policy.ActionUpdate, policy.ActionDelete)).Get("/", api.getMCPServerConfig)
			r.With(httpmw.ExtractMCPServerConfigParam(api.Database, api.HTTPAuth.Authorize,
				policy.ActionUpdate)).Patch("/", api.updateMCPServerConfig)
			r.With(httpmw.ExtractMCPServerConfigParam(api.Database, api.HTTPAuth.Authorize,
				policy.ActionDelete)).Delete("/", api.deleteMCPServerConfig)
			r.With(httpmw.ExtractMCPServerConfigParam(api.Database, api.HTTPAuth.Authorize,
				policy.ActionShare)).Get("/acl", api.mcpServerConfigACL)
			r.With(httpmw.ExtractMCPServerConfigParam(api.Database, api.HTTPAuth.Authorize,
				policy.ActionShare)).Patch("/acl", api.patchMCPServerConfigACL)
			r.With(httpmw.ExtractMCPServerConfigParam(api.Database, api.HTTPAuth.Authorize,
				policy.ActionShare)).Get("/acl/available", api.mcpServerConfigACLAvailable)
			r.With(httpmw.ExtractMCPServerConfigParam(api.Database, api.HTTPAuth.Authorize,
				policy.ActionRead)).Get("/oauth2/connect", api.mcpServerOAuth2Connect)
		})
	})
	r.Route("/chats/config/system-prompt", func(r chi.Router) {
		r.Get("/", api.getOrganizationChatSystemPrompt)
		r.Put("/", api.putOrganizationChatSystemPrompt)
	})
	r.Route("/chats/model-overrides", func(r chi.Router) {
		r.Get("/", api.getOrganizationChatModelOverrides)
		r.Put("/{context}", api.putOrganizationChatModelOverride)
	})
	r.Route("/chats/models", func(r chi.Router) {
		r.Get("/", api.listChatModelConfigsByOrganization)
		r.Post("/", api.createChatModelConfig)
		r.Route("/{model}", func(r chi.Router) {
			r.Use(httpmw.ExtractChatModelConfigParam(api.Database))
			r.Get("/", api.getChatModelConfig)
			r.Patch("/", api.updateChatModelConfig)
			r.Delete("/", api.deleteChatModelConfig)
			r.Route("/acl", func(r chi.Router) {
				r.Get("/", api.chatModelConfigACLHandler)
				r.Patch("/", api.updateChatModelConfigACL)
				r.Get("/available", api.chatModelConfigACLAvailable)
			})
		})
	})
}

func (api *API) registerOrganizationMemberChatRoutes(r chi.Router) {
	r.Route("/chats/model-overrides", func(r chi.Router) {
		r.Get("/", api.getUserChatPersonalModelOverrides)
		r.Put("/{context}", api.putUserChatPersonalModelOverride)
	})
}
