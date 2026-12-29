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
	mockAIModelConfigurationName,
	mockAIModelGPT5,
	mockAIModelNoDisplayName,
	mockAIModelNoGateway,
	mockAIModelProviderDeleted,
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
			mockAIModelProviderDeleted,
			mockAIModelNoDisplayName,
			mockAIModelConfigurationName,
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
		const cellTexts = async (name: RegExp) =>
			within(await screen.findByRole("row", { name }))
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
		// A deleted provider's recorded price no longer applies.
		expect((await cellTexts(/GPT-4\.1/)).at(-3)).toBe("Not configured");
		// A model with no display name and no catalog entry is listed by its model ID.
		expect((await cellTexts(/unlisted-model/))[0]).toContain("unlisted-model");
		// A model with no display name shows its Coder Agents configuration's name.
		expect((await cellTexts(/Nano \(configuration name\)/))[0]).toContain(
			"Nano (configuration name)",
		);
		await user.click(
			await screen.findByRole("link", {
				name: mockAIModelGPT5.display_name || mockAIModelGPT5.model,
			}),
		);
		expect(router.state.location.pathname).toBe(
			`/ai/settings/models/governance/${mockAIModelGPT5.id}`,
		);
	});

	it("offers Add model to admins who can only create AI Governance models", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
			models: [],
			providers: mockProviders,
			unsupported_providers: [],
		});
		vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
		const aiGovernanceCreator: OrganizationPermissions = {
			...MockNoOrganizationPermissions,
			viewAIModelConfigs: true,
			createAIModelConfigs: true,
		};
		renderModelsPage(
			"/ai/settings/models",
			{
				[MockDefaultOrganization.id]: aiGovernanceCreator,
				[MockOrganization2.id]: aiGovernanceCreator,
			},
			MockEntitlementsWithAIBridge,
		);

		expect(
			await screen.findByRole("button", { name: /add model/i }),
		).toBeInTheDocument();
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

	it("lists Coder Agents models when one listed organization denies AI Governance access", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => mockChatModelsByOrganization[organizationId],
		);
		vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([
			mockAIModelGPT5,
		]);
		const filter = `organization:${MockDefaultOrganization.name} organization:${MockOrganization2.name}`;
		renderModelsPage(
			`/ai/settings/models?filter=${encodeURIComponent(filter)}`,
			{
				[MockDefaultOrganization.id]: MockOrganizationPermissions,
				[MockOrganization2.id]: MockMemberPermissions,
			},
			MockEntitlementsWithAIBridge,
		);

		await waitFor(() =>
			expect(fetchedOrganizationIDs()).toEqual([
				MockDefaultOrganization.id,
				MockOrganization2.id,
			]),
		);
		expect(API.experimental.getAIModels).not.toHaveBeenCalled();
		// Member rows open the model from a link on its name.
		expect(
			await screen.findByRole("link", { name: /Claude Opus 4\.1/ }),
		).toBeInTheDocument();
		expect(
			screen.getAllByRole("columnheader").map((header) => header.textContent),
		).not.toContain("AI Gateway");
	});

	it("reports an organization whose AI Governance models fail and lists the others", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => mockChatModelsByOrganization[organizationId],
		);
		vi.spyOn(API.experimental, "getAIModels").mockImplementation(
			async (organizationId) => {
				if (organizationId === MockOrganization2.id) {
					throw new Error("AI models request failed");
				}
				return [mockAIModelGPT5];
			},
		);
		const filter = `organization:${MockDefaultOrganization.name} organization:${MockOrganization2.name}`;
		renderModelsPage(
			`/ai/settings/models?filter=${encodeURIComponent(filter)}`,
			{
				[MockDefaultOrganization.id]: MockOrganizationPermissions,
				[MockOrganization2.id]: MockOrganizationPermissions,
			},
			MockEntitlementsWithAIBridge,
		);

		expect(
			await screen.findByText("AI models request failed"),
		).toBeInTheDocument();
		expect(
			await screen.findByRole("row", { name: /GPT-5/ }),
		).toBeInTheDocument();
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
