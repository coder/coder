import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { beforeEach, expect, it, vi } from "vitest";
import { API, withDefaultFeatures } from "#/api/api";
import type { Experiment } from "#/api/typesGenerated";
import type { Permissions } from "#/modules/permissions";
import {
	MockEntitlements,
	MockNoPermissions,
	MockOrganization,
	MockOrganization2,
	MockUserMember,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { AISettingsSidebar } from "./AISettingsSidebar";

const mockAIGatewayEntitlements = {
	...MockEntitlements,
	features: withDefaultFeatures({
		aibridge: { enabled: true, entitlement: "entitled" },
	}),
};

const mockPermissions = vi.hoisted((): { current: Partial<Permissions> } => ({
	current: {},
}));
const mockExperiments = vi.hoisted((): { current: Experiment[] } => ({
	current: [],
}));

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserMember,
		permissions: { ...MockNoPermissions, ...mockPermissions.current },
	}),
}));
vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		entitlements: mockAIGatewayEntitlements,
		experiments: mockExperiments.current,
		organizations: [MockOrganization, MockOrganization2],
	}),
}));

beforeEach(() => {
	mockPermissions.current = {};
	mockExperiments.current = [];
});

it("opens Templates for an organization admin and marks it as the current page", async () => {
	const user = userEvent.setup();
	mockPermissions.current = { updateAnyTemplate: true };
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({});
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [],
		unsupported_providers: [],
	});
	const router = createMemoryRouter(
		[{ path: "/ai/settings/*", element: <AISettingsSidebar /> }],
		{ initialEntries: ["/ai/settings"] },
	);
	renderWithRouter(router);
	await user.click(await screen.findByRole("link", { name: "Templates" }));
	expect(router.state.location.pathname).toBe("/ai/settings/templates");
	await waitFor(() =>
		expect(screen.getByRole("link", { name: "Templates" })).toHaveAttribute(
			"aria-current",
			"page",
		),
	);
});

it("links organization group member readers to the Spend page", async () => {
	const user = userEvent.setup();
	const getOrganizationsSpy = vi.spyOn(API, "getOrganizations");
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({
		[MockOrganization.id]: true,
	});
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [],
		unsupported_providers: [],
	});
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings", element: <AISettingsSidebar /> },
			{ path: "/ai/settings/spend", element: <div /> },
		],
		{ initialEntries: ["/ai/settings?org=second"] },
	);
	renderWithRouter(router);
	await user.click(await screen.findByRole("link", { name: "Spend" }));
	expect(router.state.location.pathname).toBe("/ai/settings/spend");
	expect(router.state.location.search).toBe("?org=second");
	expect(getOrganizationsSpy).not.toHaveBeenCalled();
});

it("links AI Governance model readers to Models but not to Coder Agents", async () => {
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({
		[`${MockOrganization.id}.viewAIModelConfigs`]: true,
	});
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [],
		unsupported_providers: [],
	});
	renderWithRouter(
		createMemoryRouter(
			[{ path: "/ai/settings/*", element: <AISettingsSidebar /> }],
			{ initialEntries: ["/ai/settings"] },
		),
	);

	expect(
		await screen.findByRole("link", { name: /models/i }),
	).toBeInTheDocument();
	expect(
		screen.queryByRole("link", { name: "Coder Agents" }),
	).not.toBeInTheDocument();
});

it.each([
	{
		reader: "organization instruction",
		permissions: {},
		authorization: { [`${MockOrganization.id}.viewChatModelConfigs`]: true },
	},
	{
		reader: "deployment config",
		permissions: { viewDeploymentConfig: true },
		authorization: {},
	},
])(
	"links $reader readers to the Instructions page",
	async ({ permissions, authorization }) => {
		const user = userEvent.setup();
		mockPermissions.current = permissions;
		vi.spyOn(API, "checkAuthorization").mockResolvedValue(authorization);
		vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
			models: [],
			providers: [],
			unsupported_providers: [],
		});
		const router = createMemoryRouter(
			[
				{ path: "/ai/settings", element: <AISettingsSidebar /> },
				{ path: "/ai/settings/instructions", element: <div /> },
			],
			{ initialEntries: ["/ai/settings?org=second"] },
		);
		renderWithRouter(router);
		await user.click(await screen.findByRole("link", { name: "Instructions" }));
		expect(router.state.location.pathname).toBe("/ai/settings/instructions");
		expect(router.state.location.search).toBe("?org=second");
	},
);

it.each([
	{ requested: MockOrganization2.name, expectedSearch: "" },
	{
		requested: MockOrganization.name,
		expectedSearch: `?org=${MockOrganization.name}`,
	},
])(
	"keeps ?org=$requested on the Skills link only when the user can read its skills",
	async ({ requested, expectedSearch }) => {
		const user = userEvent.setup();
		mockPermissions.current = { viewAnyOrganizationSkills: true };
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			[`${MockOrganization.id}.viewOrganizationSkills`]: true,
		});
		vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
			models: [],
			providers: [],
			unsupported_providers: [],
		});
		const router = createMemoryRouter(
			[
				{ path: "/ai/settings", element: <AISettingsSidebar /> },
				{ path: "/ai/settings/skills", element: <div /> },
			],
			{ initialEntries: [`/ai/settings?org=${requested}`] },
		);
		renderWithRouter(router);
		const skillsLink = await screen.findByRole("link", { name: "Skills" });
		await waitFor(() =>
			expect(skillsLink).toHaveAttribute(
				"href",
				`/ai/settings/skills${expectedSearch}`,
			),
		);
		await user.click(skillsLink);
		expect(router.state.location.pathname).toBe("/ai/settings/skills");
		expect(router.state.location.search).toBe(expectedSearch);
	},
);

it("links an organization admin to MCP events for the organizations they manage", async () => {
	const user = userEvent.setup();
	mockExperiments.current = ["mcp-server-producer-events"];
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({
		[`${MockOrganization2.id}.editSettings`]: true,
	});
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [],
		unsupported_providers: [],
	});
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings", element: <AISettingsSidebar /> },
			{ path: "/ai/settings/mcp-events", element: <div /> },
		],
		{ initialEntries: [`/ai/settings?org=${MockOrganization2.name}`] },
	);
	renderWithRouter(router);

	await user.click(await screen.findByRole("link", { name: "MCP events" }));
	expect(router.state.location.pathname).toBe("/ai/settings/mcp-events");
	expect(router.state.location.search).toBe(`?org=${MockOrganization2.name}`);
});
