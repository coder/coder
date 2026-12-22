import { render, screen, waitFor } from "@testing-library/react";
import {
	QueryClient,
	QueryClientProvider,
	type QueryFilters,
} from "react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { API, withDefaultFeatures } from "#/api/api";
import type { Permissions } from "#/modules/permissions";
import {
	MockDefaultOrganization,
	MockEntitlements,
	MockNoPermissions,
	MockUserOwner,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { AISettingsIndexRedirect } from "./AISettingsIndexRedirect";

let permissions: Permissions = MockNoPermissions;
let entitlements = MockEntitlements;

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserOwner,
		permissions,
	}),
}));

vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		organizations: [MockDefaultOrganization],
		entitlements,
	}),
}));

beforeEach(() => {
	permissions = MockNoPermissions;
	entitlements = MockEntitlements;
});

afterEach(() => {
	vi.restoreAllMocks();
});

it("redirects a deployment administrator to Coder Agents", async () => {
	permissions = { ...MockNoPermissions, editDeploymentConfig: true };
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	vi.spyOn(API.experimental, "getChatModels").mockRejectedValue({
		isAxiosError: true,
		response: { status: 403 },
	});
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
			{
				path: "/ai/settings/coder-agents",
				element: <div>Coder Agents</div>,
			},
		],
		{ initialEntries: ["/ai/settings"] },
	);

	render(
		<QueryClientProvider client={queryClient}>
			<RouterProvider router={router} />
		</QueryClientProvider>,
	);

	await screen.findByText("Coder Agents");
	expect(router.state.location.pathname).toBe("/ai/settings/coder-agents");
});

it("redirects an organization group member reader to Spend", async () => {
	entitlements = {
		...MockEntitlements,
		features: withDefaultFeatures({
			aibridge: { enabled: true, entitlement: "entitled" },
		}),
	};
	vi.spyOn(API.experimental, "getChatModels").mockRejectedValue({
		isAxiosError: true,
		response: { status: 403 },
	});
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({
		[MockDefaultOrganization.id]: true,
	});
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
			{ path: "/ai/settings/spend", element: <div>Spend</div> },
		],
		{ initialEntries: ["/ai/settings"] },
	);

	render(
		<QueryClientProvider client={queryClient}>
			<RouterProvider router={router} />
		</QueryClientProvider>,
	);

	await screen.findByText("Spend");
	expect(router.state.location.pathname).toBe("/ai/settings/spend");
});

it("redirects an organization skills reader to Skills", async () => {
	permissions = { ...MockNoPermissions, viewAnyOrganizationSkills: true };
	vi.spyOn(API.experimental, "getChatModels").mockRejectedValue({
		isAxiosError: true,
		response: { status: 403 },
	});
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
			{ path: "/ai/settings/skills", element: <div>Skills</div> },
		],
		{ initialEntries: ["/ai/settings"] },
	);

	render(
		<QueryClientProvider client={queryClient}>
			<RouterProvider router={router} />
		</QueryClientProvider>,
	);

	await screen.findByText("Skills");
	expect(router.state.location.pathname).toBe("/ai/settings/skills");
});

const renderMemberRedirect = () => {
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [],
		unsupported_providers: [],
	});
	return renderWithRouter(
		createMemoryRouter(
			[
				{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
				{ path: "/ai/settings/mcp-servers", element: <div /> },
				{ path: "/ai/settings/providers", element: <div /> },
			],
			{ initialEntries: ["/ai/settings"] },
		),
	);
};

it.each([
	{ canShare: true, destination: "/ai/settings/mcp-servers" },
	{ canShare: false, destination: "/ai/settings/providers" },
])(
	"redirects a member to $destination when MCP sharing is $canShare",
	async ({ canShare, destination }) => {
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			[`${MockDefaultOrganization.id}.shareMCPServerConfig`]: canShare,
		});
		const { router } = renderMemberRedirect();
		await waitFor(() =>
			expect(router.state.location.pathname).toBe(destination),
		);
		expect(router.state.historyAction).toBe("REPLACE");
	},
);

it("stays on the settings index until a failed organization permission lookup recovers", async () => {
	const permissionError = new Error("Unable to load organization permissions");
	vi.spyOn(API, "checkAuthorization")
		.mockRejectedValueOnce(permissionError)
		.mockResolvedValue({
			[`${MockDefaultOrganization.id}.shareMCPServerConfig`]: true,
		});
	const { router, queryClient } = renderMemberRedirect();
	const failedPermissionLookup: QueryFilters = {
		type: "active",
		predicate: ({ state }) => state.error === permissionError,
	};
	await waitFor(() =>
		expect(
			queryClient.getQueryCache().findAll(failedPermissionLookup),
		).toHaveLength(1),
	);
	expect(router.state.location.pathname).toBe("/ai/settings");
	await queryClient.refetchQueries(failedPermissionLookup);
	await waitFor(() =>
		expect(router.state.location.pathname).toBe("/ai/settings/mcp-servers"),
	);
});
