import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { organizationChatModelsKey } from "#/api/queries/chats";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
	MockOrganization2,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import AddModelPage from "./AddModelPage/AddModelPage";
import ModelsPage from "./ModelsPage";
import OrganizationModelsLayout from "./OrganizationModelsLayout";
import {
	MockAnthropicProviderState,
	MockModelAIProviders,
	mockClaude,
	mockSecondOrganizationClaude,
} from "./testFixtures";

const mockOrganizationModels = (organizationId: string) => ({
	models: [
		organizationId === MockOrganization2.id
			? mockSecondOrganizationClaude
			: mockClaude,
	],
	providers: [MockAnthropicProviderState.providerDescriptor],
	unsupported_providers: [],
});

const renderLayout = (
	initialEntry: string,
	permissionsReady = Promise.resolve(),
) => {
	vi.spyOn(API, "checkAuthorization").mockImplementation(async ({ checks }) => {
		await permissionsReady;
		return Object.fromEntries(Object.keys(checks).map((key) => [key, true]));
	});
	const element = (
		<DashboardContext.Provider
			value={{
				entitlements: MockEntitlements,
				experiments: [],
				appearance: MockAppearanceConfig,
				buildInfo: MockBuildInfo,
				organizations: [MockDefaultOrganization, MockOrganization2],
				showOrganizations: true,
				canViewOrganizationSettings: false,
			}}
		>
			<OrganizationModelsLayout />
		</DashboardContext.Provider>
	);
	return renderWithRouter(
		createMemoryRouter(
			[
				{
					path: "/ai/settings/models",
					element,
					children: [
						{ index: true, element: <ModelsPage /> },
						{ path: "add", element: <AddModelPage /> },
					],
				},
			],
			{ initialEntries: [initialEntry] },
		),
	);
};

afterEach(() => {
	vi.restoreAllMocks();
});

describe("OrganizationModelsLayout", () => {
	it("settles instead of reloading when one organization fails", async () => {
		vi.spyOn(API, "getAIProviders").mockResolvedValue(MockModelAIProviders);
		const getChatModels = vi
			.spyOn(API.experimental, "getChatModels")
			.mockImplementation(async (organizationId) => {
				if (organizationId === MockOrganization2.id) {
					throw new Error("Failed to load models");
				}
				return mockOrganizationModels(organizationId);
			});
		const { queryClient } = renderLayout("/ai/settings/models?filter=");

		await screen.findByText("Failed to load models");
		await screen.findByRole("button", {
			name: /Claude Sonnet 4\.6/,
		});
		// Once nothing is fetching, a reload loop would have refetched.
		// Settled means one fetch from the layout and one when the page mounts.
		await waitFor(() => expect(queryClient.isFetching()).toBe(0));
		expect(
			getChatModels.mock.calls.filter(
				([organizationId]) => organizationId === MockOrganization2.id,
			),
		).toHaveLength(2);
	});

	it("tabs to the permission recovery link instead of the add form for a missing organization", async () => {
		const user = userEvent.setup();
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(async (id) =>
			mockOrganizationModels(id),
		);
		renderLayout("/ai/settings/models/add?org=missing");
		const recoveryLink = await screen.findByRole("link", {
			name: "Go to workspaces",
		});
		await user.tab();
		expect(recoveryLink).toHaveFocus();
	});

	it("waits for organization permissions before loading the models page", async () => {
		const permissions = Promise.withResolvers<undefined>();
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(async (id) =>
			mockOrganizationModels(id),
		);
		const getAIProviders = vi
			.spyOn(API, "getAIProviders")
			.mockResolvedValue(MockModelAIProviders);
		const { queryClient } = renderLayout(
			`/ai/settings/models?org=${MockDefaultOrganization.name}`,
			permissions.promise,
		);

		await waitFor(() => {
			for (const org of [MockDefaultOrganization, MockOrganization2]) {
				expect(
					queryClient.getQueryState(organizationChatModelsKey(org.id))?.status,
				).toBe("success");
			}
			const checkedOrganizations = vi
				.mocked(API.checkAuthorization)
				.mock.calls.map(
					([{ checks }]) =>
						new Set(
							Object.values(checks).map(({ object }) => object.organization_id),
						),
				);
			expect(checkedOrganizations).toContainEqual(
				new Set([MockDefaultOrganization.id]),
			);
		});
		expect(getAIProviders).not.toHaveBeenCalled();
		permissions.resolve(undefined);
		await waitFor(() => expect(getAIProviders).toHaveBeenCalled());
	});
});
