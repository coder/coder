import fs from "node:fs";
import path from "node:path";
import { HttpResponse, http } from "msw";
import type {
	CreateUserSecretRequest,
	CreateWorkspaceBuildRequest,
	UpdateUserSecretRequest,
	UserSecret,
} from "#/api/typesGenerated";
import { permissionChecks } from "#/modules/permissions";
import * as M from "./entities";
import { MockGroup, MockWorkspaceQuota } from "./entities";

/** MockFoundation's versions, newest first. */
const mockFoundationVersions = [
	M.MockFoundationVersion,
	M.MockFoundationOlderVersion,
];

export const handlers = [
	http.get("/api/v2/templates/:templateId/daus", () => {
		return HttpResponse.json(M.MockTemplateDAUResponse);
	}),

	http.get("/api/v2/insights/daus", () => {
		return HttpResponse.json(M.MockDeploymentDAUResponse);
	}),
	// Workspace proxies
	http.get("/api/v2/regions", () => {
		return HttpResponse.json({
			regions: M.MockWorkspaceProxies,
		});
	}),
	http.get("/api/v2/workspaceproxies", () => {
		return HttpResponse.json({
			regions: M.MockWorkspaceProxies,
		});
	}),
	// build info
	http.get("/api/v2/buildinfo", () => {
		return HttpResponse.json(M.MockBuildInfo);
	}),

	// experiments
	http.get("/api/v2/experiments", () => {
		return HttpResponse.json(M.MockExperiments);
	}),

	// update check
	http.get("/api/v2/updatecheck", () => {
		return HttpResponse.json(M.MockUpdateCheck);
	}),

	// organizations
	http.get("/api/v2/organizations", () => {
		return HttpResponse.json([M.MockDefaultOrganization]);
	}),
	http.get("/api/v2/organizations/:organizationId", () => {
		return HttpResponse.json(M.MockOrganization);
	}),
	http.get(
		"/api/v2/organizations/:organizationId/templates/:templateId",
		() => {
			return HttpResponse.json(M.MockTemplate);
		},
	),
	http.get("/api/v2/organizations/:organizationId/templates", () => {
		return HttpResponse.json([M.MockTemplate]);
	}),
	http.get("/api/v2/organizations/:organizationId/members/roles", () => {
		return HttpResponse.json([
			M.MockOrganizationAdminRole,
			M.MockOrganizationUserAdminRole,
			M.MockOrganizationTemplateAdminRole,
			M.MockOrganizationAuditorRole,
		]);
	}),
	http.get("/api/v2/organizations/:organizationId/paginated-members", () => {
		return HttpResponse.json({
			members: [M.MockOrganizationMember, M.MockOrganizationMember2],
			count: 2,
		});
	}),
	http.delete(
		"/api/v2/organizations/:organizationId/members/:userId",
		async () => {
			return new HttpResponse(null, { status: 204 });
		},
	),

	// chat models
	http.get(
		"/api/v2/organizations/:organizationId/chats/models/:modelId/acl/available",
		() => HttpResponse.json(M.MockChatModelACLAvailable),
	),
	http.get(
		"/api/v2/organizations/:organizationId/chats/models/:modelId/acl",
		() => HttpResponse.json(M.MockChatModelACL),
	),
	http.patch(
		"/api/v2/organizations/:organizationId/chats/models/:modelId/acl",
		() => new HttpResponse(null, { status: 204 }),
	),
	http.get(
		"/api/v2/organizations/:organizationId/mcp-servers/:serverId/acl/available",
		() => HttpResponse.json(M.MockMCPServerConfigACLAvailable),
	),
	http.get(
		"/api/v2/organizations/:organizationId/mcp-servers/:serverId/acl",
		() => HttpResponse.json(M.MockMCPServerConfigACL),
	),
	http.patch(
		"/api/v2/organizations/:organizationId/mcp-servers/:serverId/acl",
		() => new HttpResponse(null, { status: 204 }),
	),

	// templates
	http.get("/api/v2/templates", () => {
		return HttpResponse.json([M.MockTemplate]);
	}),
	http.get("/api/v2/templates/examples", () => {
		return HttpResponse.json([M.MockTemplateExample, M.MockTemplateExample2]);
	}),
	http.get("/api/v2/templates/:templateId", () => {
		return HttpResponse.json(M.MockTemplate);
	}),
	http.get("/api/v2/templates/:templateId/versions", () => {
		return HttpResponse.json([M.MockTemplateVersion2, M.MockTemplateVersion]);
	}),
	http.patch("/api/v2/templates/:templateId/versions", () => {
		return new HttpResponse(null, { status: 200 });
	}),
	http.patch("/api/v2/templates/:templateId", () => {
		return HttpResponse.json(M.MockTemplate);
	}),
	http.get("/api/v2/templateversions/:templateVersionId", () => {
		return HttpResponse.json(M.MockTemplateVersion);
	}),
	http.get("/api/v2/templateversions/:templateVersionId/resources", () => {
		return HttpResponse.json([
			M.MockWorkspaceResource,
			M.MockWorkspaceVolumeResource,
			M.MockWorkspaceImageResource,
			M.MockWorkspaceContainerResource,
		]);
	}),
	http.get(
		"/api/v2/templateversions/:templateVersionId/rich-parameters",
		() => {
			return HttpResponse.json([]);
		},
	),
	http.post(
		"/api/v2/templateversions/:templateVersionId/dynamic-parameters/evaluate",
		() => {
			return HttpResponse.json({
				id: 0,
				diagnostics: [],
				parameters: [],
			});
		},
	),
	http.get("/api/v2/templateversions/:templateVersionId/external-auth", () => {
		return HttpResponse.json([]);
	}),
	http.get("/api/v2/templateversions/:templateversionId/logs", () => {
		return HttpResponse.json(M.MockWorkspaceBuildLogs);
	}),
	http.get(
		"api/v2/organizations/:organizationId/templates/:templateName/versions/:templateVersionName",
		() => {
			return HttpResponse.json(M.MockTemplateVersion);
		},
	),
	http.get(
		"api/v2/organizations/:organizationId/templates/:templateName/versions/:templateVersionName/previous",
		() => {
			return HttpResponse.json(M.MockTemplateVersion2);
		},
	),
	http.delete("/api/v2/templates/:templateId", () => {
		return HttpResponse.json(M.MockTemplate);
	}),

	// users
	http.get("/api/v2/users", () => {
		return HttpResponse.json({
			users: [M.MockUserOwner, M.MockUserMember, M.SuspendedMockUser],
			count: 26,
		});
	}),
	http.post("/api/v2/users", () => {
		return HttpResponse.json(M.MockUserOwner);
	}),
	http.get("/api/v2/users/:userid/login-type", () => {
		return HttpResponse.json({
			login_type: "password",
		});
	}),
	http.get("/api/v2/users/me/organizations", () => {
		return HttpResponse.json([M.MockOrganization]);
	}),
	http.get("/api/v2/users/me/organizations/:organizationId", () => {
		return HttpResponse.json(M.MockOrganization);
	}),
	http.post("/api/v2/users/login", () => {
		return HttpResponse.json(M.MockSessionToken);
	}),
	http.post("/api/v2/users/logout", () => {
		return new HttpResponse(null, { status: 200 });
	}),
	http.get("/api/v2/users/me", () => {
		return HttpResponse.json(M.MockUserOwner);
	}),
	http.get("/api/v2/users/me/appearance", () => {
		return HttpResponse.json(M.MockUserAppearanceSettings);
	}),
	http.post("/api/v2/users/me/keys", () => {
		return HttpResponse.json(M.MockAPIKey);
	}),
	http.get("/api/v2/users/authmethods", () => {
		return HttpResponse.json(M.MockAuthMethodsPasswordOnly);
	}),
	http.get("/api/v2/users/roles", () => {
		return HttpResponse.json(M.MockSiteRoles);
	}),
	http.post("/api/v2/authcheck", () => {
		const permissions = [
			...Object.keys(permissionChecks),
			"canUpdateTemplate",
			"updateWorkspace",
		];
		const response = Object.fromEntries(
			permissions.map((permission) => [permission, true]),
		);

		return HttpResponse.json(response);
	}),
	http.get("/api/v2/users/:userId/gitsshkey", () => {
		return HttpResponse.json(M.MockGitSSHKey);
	}),
	http.get("/api/v2/users/:userId/secrets", () => {
		return HttpResponse.json(M.MockUserSecrets);
	}),
	http.get("/api/v2/users/:userId/secrets/:name", ({ params }) => {
		const secret = M.MockUserSecrets.find(
			(secret) => secret.name === params.name,
		);
		if (!secret) {
			return HttpResponse.json(
				{ message: "Secret not found." },
				{ status: 404 },
			);
		}
		return HttpResponse.json(secret);
	}),
	http.post("/api/v2/users/:userId/secrets", async ({ request }) => {
		const body = (await request.json()) as CreateUserSecretRequest;
		return HttpResponse.json(userSecretFromCreateRequest(body), {
			status: 201,
		});
	}),
	http.post("/api/v2/users/:userId/secrets/batch", () => {
		return HttpResponse.json(M.MockImportedUserSecrets, { status: 201 });
	}),
	http.patch(
		"/api/v2/users/:userId/secrets/:name",
		async ({ request, params }) => {
			const body = (await request.json()) as UpdateUserSecretRequest;
			const existing = M.MockUserSecrets.find(
				(secret) => secret.name === params.name,
			);
			if (!existing) {
				return HttpResponse.json(
					{ message: "Secret not found." },
					{ status: 404 },
				);
			}
			return HttpResponse.json(userSecretFromUpdateRequest(existing, body));
		},
	),
	http.delete("/api/v2/users/:userId/secrets/:name", () => {
		return new HttpResponse(null, { status: 204 });
	}),
	http.get("/api/v2/users/:userId/workspace/:workspaceName", () => {
		return HttpResponse.json(M.MockWorkspace);
	}),

	// First user
	http.get("/api/v2/users/first", () => {
		return new HttpResponse(null, { status: 200 });
	}),
	http.post("/api/v2/users/first", () => {
		return HttpResponse.json(M.MockUserOwner);
	}),

	// workspaces
	http.get("/api/v2/workspaces", () => {
		return HttpResponse.json(M.MockWorkspacesResponse);
	}),
	http.get("/api/v2/workspaces/:workspaceId", () => {
		return HttpResponse.json(M.MockWorkspace);
	}),
	http.put("/api/v2/workspaces/:workspaceId/autostart", () => {
		return new HttpResponse(null, { status: 200 });
	}),
	http.put("/api/v2/workspaces/:workspaceId/ttl", () => {
		return new HttpResponse(null, { status: 200 });
	}),
	http.put("/api/v2/workspaces/:workspaceId/extend", () => {
		return new HttpResponse(null, { status: 200 });
	}),
	http.get("/api/v2/workspaces/:workspaceId/resolve-autostart", () => {
		return HttpResponse.json({ parameter_mismatch: false });
	}),

	// workspace builds
	http.post("/api/v2/workspaces/:workspaceId/builds", async ({ request }) => {
		const { transition } =
			(await request.json()) as CreateWorkspaceBuildRequest;
		const transitionToBuild = {
			start: M.MockWorkspaceBuild,
			stop: M.MockWorkspaceBuildStop,
			delete: M.MockWorkspaceBuildDelete,
		};
		const result = transitionToBuild[transition];
		return HttpResponse.json(result);
	}),
	http.get("/api/v2/workspaces/:workspaceId/builds", () => {
		return HttpResponse.json(M.MockBuilds);
	}),
	http.get("/api/v2/workspaces/:workspaceId/port-share", () => {
		return HttpResponse.json(M.MockSharedPortsResponse);
	}),
	http.get(
		"/api/v2/users/:username/workspace/:workspaceName/builds/:buildNumber",
		() => {
			return HttpResponse.json(M.MockWorkspaceBuild);
		},
	),
	http.get("/api/v2/workspacebuilds/:workspaceBuildId/resources", () => {
		return HttpResponse.json([
			M.MockWorkspaceResource,
			M.MockWorkspaceVolumeResource,
			M.MockWorkspaceImageResource,
			M.MockWorkspaceContainerResource,
		]);
	}),
	http.patch("/api/v2/workspacebuilds/:workspaceBuildId/cancel", () => {
		return HttpResponse.json(M.MockCancellationMessage);
	}),
	http.get("/api/v2/workspacebuilds/:workspaceBuildId/logs", () => {
		return HttpResponse.json(M.MockWorkspaceBuildLogs);
	}),
	http.get("/api/v2/entitlements", () => {
		return HttpResponse.json(M.MockEntitlements);
	}),

	// Audit
	http.get("/api/v2/audit", ({ request }) => {
		const { searchParams } = new URL(request.url);
		const filter = searchParams.get("q") as string;
		const logs =
			filter === "resource_type:workspace action:create"
				? [M.MockAuditLog]
				: [M.MockAuditLog, M.MockAuditLog2];
		return HttpResponse.json({
			audit_logs: logs,
			count: logs.length,
		});
	}),

	// Applications host
	http.get("/api/v2/applications/host", () => {
		return HttpResponse.json({ host: "*.dev.coder.com" });
	}),

	// Groups
	http.get("/api/v2/organizations/:organizationId/groups", () => {
		return HttpResponse.json([M.MockGroup]);
	}),

	http.post("/api/v2/organizations/:organizationId/groups", () => {
		return HttpResponse.json(M.MockGroup, { status: 201 });
	}),

	http.get("/api/v2/groups/:groupId", () => {
		return HttpResponse.json(MockGroup);
	}),

	http.patch("/api/v2/groups/:groupId", () => {
		return HttpResponse.json(MockGroup);
	}),

	http.delete("/api/v2/groups/:groupId", () => {
		return new HttpResponse(null, { status: 204 });
	}),

	http.get("/api/v2/workspace-quota/:userId", () => {
		return HttpResponse.json(MockWorkspaceQuota);
	}),

	http.get("/api/v2/appearance", () => {
		return HttpResponse.json(M.MockAppearanceConfig);
	}),

	http.get("/api/v2/deployment/stats", () => {
		return HttpResponse.json(M.MockDeploymentStats);
	}),

	http.get("/api/v2/deployment/config", () => {
		return HttpResponse.json(M.MockDeploymentConfig);
	}),

	http.get("/api/v2/workspacebuilds/:workspaceBuildId/parameters", () => {
		return HttpResponse.json([
			M.MockWorkspaceBuildParameter1,
			M.MockWorkspaceBuildParameter2,
			M.MockWorkspaceBuildParameter3,
			M.MockWorkspaceBuildParameter4,
			M.MockWorkspaceBuildParameter5,
		]);
	}),

	http.post("/api/v2/files", () => {
		return HttpResponse.json({
			hash: "some-file-hash",
		});
	}),

	http.get("/api/v2/files/:fileId", () => {
		const fileBuffer = fs.readFileSync(
			path.resolve(__dirname, "./templateFiles.tar"),
		);

		return new HttpResponse(fileBuffer);
	}),

	http.get("/api/v2/templateversions/:templateVersionId/parameters", () => {
		return HttpResponse.json([
			M.MockTemplateVersionParameter1,
			M.MockTemplateVersionParameter2,
			M.MockTemplateVersionParameter3,
		]);
	}),

	http.get("/api/v2/templateversions/:templateVersionId/variables", () => {
		return HttpResponse.json([
			M.MockTemplateVersionVariable1,
			M.MockTemplateVersionVariable2,
			M.MockTemplateVersionVariable3,
		]);
	}),

	http.get("/api/v2/deployment/ssh", () => {
		return HttpResponse.json(M.MockDeploymentSSH);
	}),

	http.get("/api/v2/workspaceagents/:agent/logs", () => {
		return HttpResponse.json(M.MockWorkspaceAgentLogs);
	}),

	http.get("/api/v2/debug/health", () => {
		return HttpResponse.json(M.MockHealth);
	}),

	http.get("/api/v2/workspaceagents/:agent/listening-ports", () => {
		return HttpResponse.json(M.MockListeningPortsResponse);
	}),

	// foundations
	http.get("/api/experimental/organizations/:organization/foundations", () => {
		return HttpResponse.json([M.MockFoundation]);
	}),
	http.get("/api/experimental/foundations/:foundationId", () => {
		return HttpResponse.json(M.MockFoundation);
	}),
	http.delete("/api/experimental/foundations/:foundationId", () => {
		return new HttpResponse(null, { status: 204 });
	}),
	http.get("/api/experimental/foundations/:foundationId/impact", () => {
		return HttpResponse.json(M.MockFoundationImpact);
	}),
	http.get("/api/experimental/foundations/:foundationId/versions", () => {
		return HttpResponse.json(mockFoundationVersions);
	}),
	http.get(
		"/api/experimental/foundations/:foundationId/versions/:versionId",
		({ params }) => {
			const version = mockFoundationVersions.find(
				(item) => item.id === params.versionId,
			);
			return version
				? HttpResponse.json(version)
				: HttpResponse.json({ message: "Not found." }, { status: 404 });
		},
	),
];

function userSecretFromCreateRequest(
	request: CreateUserSecretRequest,
): UserSecret {
	const now = "2026-05-04T00:00:00Z";
	return {
		id: `secret-${request.name}`,
		name: request.name,
		description: request.description ?? "",
		env_name: request.env_name ?? "",
		file_path: request.file_path ?? "",
		enabled: request.enabled ?? true,
		created_at: now,
		updated_at: now,
	};
}

function userSecretFromUpdateRequest(
	secret: UserSecret,
	request: UpdateUserSecretRequest,
): UserSecret {
	return {
		...secret,
		description: request.description ?? secret.description,
		env_name: request.env_name ?? secret.env_name,
		file_path: request.file_path ?? secret.file_path,
		updated_at: "2026-05-04T00:00:00Z",
	};
}
