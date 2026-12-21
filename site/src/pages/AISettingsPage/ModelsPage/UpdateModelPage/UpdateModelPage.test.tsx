import { waitFor } from "@testing-library/react";
import type { QueryClient } from "react-query";
import { createMemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { aiModels } from "#/api/queries/aiProviders";
import { chatModelKey, organizationChatModelsKey } from "#/api/queries/chats";
import type { AIModel, Entitlements } from "#/api/typesGenerated";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import type { OrganizationPermissions } from "#/modules/permissions/organizations";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
	MockEntitlementsWithAIBridge,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import {
	createTestQueryClient,
	renderWithRouter,
} from "#/testHelpers/renderHelpers";
import { pageTitle } from "#/utils/page";
import {
	CONFIGURATION_SEARCH_PARAM,
	OrganizationModelsContext,
} from "../organizationModels";
import {
	MockOpenAIProviderState,
	mockAIModel,
	mockGPT5,
} from "../testFixtures";
import UpdateModelPage from "./UpdateModelPage";

const renderUpdateModelPage = ({
	permissions = MockOrganizationPermissions,
	entitlements = MockEntitlementsWithAIBridge,
	queryClient = createTestQueryClient(),
}: {
	permissions?: OrganizationPermissions;
	entitlements?: Entitlements;
	/** Lets a test seed the cache, as earlier pages would have. */
	queryClient?: QueryClient;
} = {}) => {
	const element = (
		<DashboardContext.Provider
			value={{
				entitlements,
				experiments: [],
				appearance: MockAppearanceConfig,
				buildInfo: MockBuildInfo,
				organizations: [MockDefaultOrganization],
				showOrganizations: false,
				canViewOrganizationSettings: false,
			}}
		>
			<OrganizationModelsContext.Provider
				value={{
					organization: MockDefaultOrganization,
					accessibleOrganizations: [MockDefaultOrganization],
					permissions,
					permissionsByOrganization: {
						[MockDefaultOrganization.id]: permissions,
					},
					requestedOrganizationDenied: false,
				}}
			>
				<UpdateModelPage />
			</OrganizationModelsContext.Provider>
		</DashboardContext.Provider>
	);
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings/models/:modelId", element },
			{
				path: "/ai/settings/models/governance/:aiModelId",
				element: <div>AI Governance model page</div>,
			},
		],
		{ initialEntries: [`/ai/settings/models/${mockGPT5.id}`] },
	);
	return renderWithRouter(router, queryClient);
};

beforeEach(() => {
	vi.spyOn(API.experimental, "getChatModel").mockResolvedValue(mockGPT5);
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [mockGPT5],
		providers: [MockOpenAIProviderState.providerDescriptor],
		unsupported_providers: [],
	});
	vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([mockAIModel]);
});

afterEach(() => {
	vi.restoreAllMocks();
});

describe("UpdateModelPage", () => {
	it("sends users who can read AI Governance models to the model's page, with this configuration open", async () => {
		const { router } = renderUpdateModelPage();

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/ai/settings/models/governance/${mockAIModel.id}`,
			),
		);
		const params = new URLSearchParams(router.state.location.search);
		expect(params.get("org")).toBe(MockDefaultOrganization.name);
		expect(params.get(CONFIGURATION_SEARCH_PARAM)).toBe(mockGPT5.id);
	});

	it("waits for a fresh AI Governance model list before showing the edit form", async () => {
		// The list cached before this configuration was added has no model
		// for it yet.
		const queryClient = createTestQueryClient();
		queryClient.setQueryData(aiModels(MockDefaultOrganization.id).queryKey, []);
		let resolveList: (models: AIModel[]) => void = () => {};
		vi.spyOn(API.experimental, "getAIModels").mockReturnValue(
			new Promise((resolve) => {
				resolveList = resolve;
			}),
		);
		const { router } = renderUpdateModelPage({ queryClient });

		await waitFor(() =>
			expect(API.experimental.getAIModels).toHaveBeenCalled(),
		);
		// The configuration has loaded, so only the AI Governance model list
		// keeps the loader up.
		await waitFor(() => {
			expect(
				queryClient.getQueryData(
					chatModelKey(MockDefaultOrganization.id, mockGPT5.id),
				),
			).toBeDefined();
			expect(
				queryClient.getQueryData(
					organizationChatModelsKey(MockDefaultOrganization.id),
				),
			).toBeDefined();
		});
		expect(document.title).toBe(pageTitle("Loading...", "AI settings"));
		resolveList([mockAIModel]);
		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/ai/settings/models/governance/${mockAIModel.id}`,
			),
		);
	});

	it("doesn't ask for AI Governance models without the AI Governance license", async () => {
		const { router } = renderUpdateModelPage({
			entitlements: MockEntitlements,
		});

		await waitFor(() =>
			expect(document.title).toBe(
				pageTitle(mockGPT5.display_name, "AI settings"),
			),
		);
		expect(router.state.location.pathname).toBe(
			`/ai/settings/models/${mockGPT5.id}`,
		);
		expect(API.experimental.getAIModels).not.toHaveBeenCalled();
	});

	it("keeps the configuration page when the model's provider is deleted, so it can be reconnected", async () => {
		vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([
			{ ...mockAIModel, provider: { ...mockAIModel.provider, deleted: true } },
		]);
		const { router } = renderUpdateModelPage();

		await waitFor(() =>
			expect(document.title).toBe(
				pageTitle(mockGPT5.display_name, "AI settings"),
			),
		);
		expect(router.state.location.pathname).toBe(
			`/ai/settings/models/${mockGPT5.id}`,
		);
	});

	it("keeps the configuration page for users who can't read AI Governance models", async () => {
		const { router } = renderUpdateModelPage({
			permissions: {
				...MockOrganizationPermissions,
				viewAIModelConfigs: false,
			},
		});

		await waitFor(() =>
			expect(document.title).toBe(
				pageTitle(mockGPT5.display_name, "AI settings"),
			),
		);
		expect(router.state.location.pathname).toBe(
			`/ai/settings/models/${mockGPT5.id}`,
		);
		expect(API.experimental.getAIModels).not.toHaveBeenCalled();
	});
});
