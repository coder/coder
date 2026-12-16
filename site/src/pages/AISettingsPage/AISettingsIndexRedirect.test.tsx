import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "react-query";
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

it("redirects an organization MCP sharer to MCP servers", async () => {
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [],
		unsupported_providers: [],
	});
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({
		[`${MockDefaultOrganization.id}.shareMCPServerConfig`]: true,
	});
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
			{
				path: "/ai/settings/mcp-servers",
				element: <div>Organization MCP servers</div>,
			},
			{ path: "/ai/settings/providers", element: <div>AI providers</div> },
		],
		{ initialEntries: ["/ai/settings"] },
	);

	render(
		<QueryClientProvider client={queryClient}>
			<RouterProvider router={router} />
		</QueryClientProvider>,
	);

	await screen.findByText("Organization MCP servers");
	expect(router.state.location.pathname).toBe("/ai/settings/mcp-servers");
});

it("falls back to AI providers when the member cannot share MCP servers", async () => {
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [],
		unsupported_providers: [],
	});
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({
		[`${MockDefaultOrganization.id}.shareMCPServerConfig`]: false,
	});
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
			{
				path: "/ai/settings/mcp-servers",
				element: <div>Organization MCP servers</div>,
			},
			{ path: "/ai/settings/providers", element: <div>AI providers</div> },
		],
		{ initialEntries: ["/ai/settings"] },
	);

	render(
		<QueryClientProvider client={queryClient}>
			<RouterProvider router={router} />
		</QueryClientProvider>,
	);

	await screen.findByText("AI providers");
	expect(router.state.location.pathname).toBe("/ai/settings/providers");
});

it("shows an error without redirecting when MCP sharing permission lookup fails", async () => {
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [],
		unsupported_providers: [],
	});
	vi.spyOn(API, "checkAuthorization").mockRejectedValue(
		new Error("Unable to load organization permissions"),
	);
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
			{
				path: "/ai/settings/mcp-servers",
				element: <div>Organization MCP servers</div>,
			},
			{ path: "/ai/settings/providers", element: <div>AI providers</div> },
		],
		{ initialEntries: ["/ai/settings"] },
	);

	render(
		<QueryClientProvider client={queryClient}>
			<RouterProvider router={router} />
		</QueryClientProvider>,
	);

	await screen.findByRole("alert");
	expect(screen.getByRole("alert")).toHaveTextContent(
		"Unable to load organization permissions",
	);
	expect(router.state.location.pathname).toBe("/ai/settings");
});
