import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { OrganizationChatModelsResponse } from "#/api/typesGenerated";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import type { OrganizationPermissions } from "#/modules/permissions/organizations";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
	MockEntitlementsWithAIBridge,
	MockNoOrganizationPermissions,
	MockOrganization2,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import ModelsPage from "./ModelsPage";
import { OrganizationModelsContext } from "./organizationModels";
import {
	MockAnthropicProviderState,
	MockModelAIProviders,
	MockOpenAIProviderState,
	mockAIModelConfigsDisabled,
	mockAIModelGPT5,
	mockAIModelNoGateway,
	mockClaude,
	mockGPT5,
	mockSecondOrganizationClaude,
} from "./testFixtures";

const mockProviders = [
	MockOpenAIProviderState.providerDescriptor,
	MockAnthropicProviderState.providerDescriptor,
];

const mockChatModelsByOrganization: Record<
	string,
	OrganizationChatModelsResponse
> = {
	[MockDefaultOrganization.id]: {
		models: [mockGPT5, mockClaude],
		providers: mockProviders,
		unsupported_providers: [],
	},
	[MockOrganization2.id]: {
		models: [mockSecondOrganizationClaude],
		providers: mockProviders,
		unsupported_providers: [],
	},
};

/** Full permissions without AI Governance access, so the page lists Coder Agents models. */
const MockMemberPermissions: OrganizationPermissions = {
	...MockOrganizationPermissions,
	viewAIModelConfigs: false,
};

const renderModelsPage = (
	initialEntry = "/ai/settings/models",
	permissionsByOrganization: Record<string, OrganizationPermissions> = {
		[MockDefaultOrganization.id]: MockMemberPermissions,
		[MockOrganization2.id]: MockMemberPermissions,
	},
	entitlements = MockEntitlements,
) => {
	const element = (
		<DashboardContext.Provider
			value={{
				entitlements,
				experiments: [],
				appearance: MockAppearanceConfig,
				buildInfo: MockBuildInfo,
				organizations: [MockDefaultOrganization, MockOrganization2],
				showOrganizations: true,
				canViewOrganizationSettings: false,
			}}
		>
			<OrganizationModelsContext.Provider
				value={{
					organization: MockDefaultOrganization,
					accessibleOrganizations: [MockDefaultOrganization, MockOrganization2],
					permissions: permissionsByOrganization[MockDefaultOrganization.id],
					permissionsByOrganization,
					requestedOrganizationDenied: false,
				}}
			>
				<ModelsPage />
			</OrganizationModelsContext.Provider>
		</DashboardContext.Provider>
	);

	return renderWithRouter(
		createMemoryRouter([{ path: "/ai/settings/models", element }], {
			initialEntries: [initialEntry],
		}),
	);
};

beforeEach(() => {
	vi.spyOn(API, "getAIProviders").mockResolvedValue(MockModelAIProviders);
});

afterEach(() => {
	vi.restoreAllMocks();
});

const fetchedOrganizationIDs = () =>
	vi
		.mocked(API.experimental.getChatModels)
		.mock.calls.map(([organizationId]) => organizationId);

describe("ModelsPage", () => {
	it("fetches the active organization by default and every organization once its chip is removed", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => mockChatModelsByOrganization[organizationId],
		);
		const user = userEvent.setup();
		const { router } = renderModelsPage("/ai/settings/models?page=2");

		await waitFor(() =>
			expect(fetchedOrganizationIDs()).toEqual([MockDefaultOrganization.id]),
		);

		await user.click(
			await screen.findByRole("button", {
				name: `Remove organization:${MockDefaultOrganization.name}`,
			}),
		);

		await waitFor(() =>
			expect(fetchedOrganizationIDs()).toEqual([
				MockDefaultOrganization.id,
				MockOrganization2.id,
			]),
		);
		expect(new URLSearchParams(router.state.location.search).has("page")).toBe(
			false,
		);
	});

	it("fetches every organization named in the filter, ignoring case", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => mockChatModelsByOrganization[organizationId],
		);
		const query = [
			`organization:${MockDefaultOrganization.name.toUpperCase()}`,
			`organization:${MockOrganization2.name}`,
		].join(" ");
		renderModelsPage(`/ai/settings/models?filter=${encodeURIComponent(query)}`);

		await waitFor(() =>
			expect(fetchedOrganizationIDs()).toEqual([
				MockDefaultOrganization.id,
				MockOrganization2.id,
			]),
		);
	});

	it("lists AI Governance models for organization admins and opens their page", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => mockChatModelsByOrganization[organizationId],
		);
		vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([
			mockAIModelGPT5,
			mockAIModelNoGateway,
			mockAIModelConfigsDisabled,
		]);
		const user = userEvent.setup();
		const { router } = renderModelsPage(
			"/ai/settings/models",
			{
				[MockDefaultOrganization.id]: MockOrganizationPermissions,
				[MockOrganization2.id]: MockOrganizationPermissions,
			},
			MockEntitlementsWithAIBridge,
		);

		await waitFor(() =>
			expect(API.experimental.getAIModels).toHaveBeenCalledWith(
				MockDefaultOrganization.id,
			),
		);
		// Clickable rows take the button role.
		const cellTexts = async (name: RegExp) =>
			within(await screen.findByRole("button", { name }))
				.getAllByRole("cell")
				.map((cell) => cell.textContent);
		expect(
			screen.getAllByRole("columnheader").map((header) => header.textContent),
		).toEqual(expect.arrayContaining(["AI Gateway", "Coder Agents"]));
		// AI Gateway, then the Coder Agents configuration count, before the
		// open-model column.
		expect((await cellTexts(/GPT-5/)).slice(-3, -1)).toEqual([
			"Configured",
			"1",
		]);
		expect((await cellTexts(/GPT-4o \(no gateway\)/)).slice(-3, -1)).toEqual([
			"Not configured",
			"1",
		]);
		// The name cell shows Default for the default configuration's model and
		// Disabled when every configuration is disabled.
		expect((await cellTexts(/GPT-5/))[0]).toContain("Default");
		expect((await cellTexts(/GPT-4o mini/))[0]).toContain("Disabled");
		await user.click(
			await screen.findByText(
				mockAIModelGPT5.display_name || mockAIModelGPT5.model,
			),
		);
		expect(router.state.location.pathname).toBe(
			`/ai/settings/models/governance/${mockAIModelGPT5.id}`,
		);
	});

	it("lists Coder Agents models for organization admins without the AI Governance license", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => mockChatModelsByOrganization[organizationId],
		);
		vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([
			mockAIModelGPT5,
		]);
		renderModelsPage("/ai/settings/models", {
			[MockDefaultOrganization.id]: MockOrganizationPermissions,
			[MockOrganization2.id]: MockOrganizationPermissions,
		});

		await waitFor(() =>
			expect(fetchedOrganizationIDs()).toEqual([MockDefaultOrganization.id]),
		);
		expect(API.experimental.getAIModels).not.toHaveBeenCalled();
	});

	it.each([
		{
			name: "the only listed organization over the active one",
			filter: `organization:${MockOrganization2.name}`,
			activePermissions: MockOrganizationPermissions,
		},
		{
			name: "a listed organization when the active one denies it",
			filter: `organization:${MockDefaultOrganization.name} organization:${MockOrganization2.name}`,
			activePermissions: MockNoOrganizationPermissions,
		},
	])("adds models to $name", async ({ filter, activePermissions }) => {
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => mockChatModelsByOrganization[organizationId],
		);
		const user = userEvent.setup();
		const { router } = renderModelsPage(
			`/ai/settings/models?filter=${encodeURIComponent(filter)}`,
			{
				[MockDefaultOrganization.id]: activePermissions,
				[MockOrganization2.id]: MockOrganizationPermissions,
			},
		);

		await user.click(await screen.findByRole("button", { name: /add model/i }));
		await user.click(await screen.findByRole("menuitem", { name: /OpenAI/ }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/ai/settings/models/add"),
		);
		expect(new URLSearchParams(router.state.location.search).get("org")).toBe(
			MockOrganization2.name,
		);
	});
});
