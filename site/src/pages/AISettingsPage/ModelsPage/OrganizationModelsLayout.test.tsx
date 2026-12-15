import { screen, waitFor } from "@testing-library/react";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
	MockOrganization2,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import ModelsPage from "./ModelsPage";
import OrganizationModelsLayout from "./OrganizationModelsLayout";
import {
	MockAnthropicProviderState,
	MockModelAIProviders,
	mockClaude,
} from "./testFixtures";

afterEach(() => {
	vi.restoreAllMocks();
});

describe("OrganizationModelsLayout", () => {
	it("settles instead of reloading when one organization fails", async () => {
		vi.spyOn(API, "getAIProviders").mockResolvedValue(MockModelAIProviders);
		// Deny AI Governance access so the page lists Coder Agents models, whose
		// failure the layout reports.
		vi.spyOn(API, "checkAuthorization").mockImplementation(async ({ checks }) =>
			Object.fromEntries(
				Object.keys(checks).map((key) => [
					key,
					!key.endsWith(".viewAIModelConfigs"),
				]),
			),
		);
		const getChatModels = vi
			.spyOn(API.experimental, "getChatModels")
			.mockImplementation(async (organizationId) => {
				if (organizationId === MockOrganization2.id) {
					throw new Error("Failed to load models");
				}
				return {
					models: [mockClaude],
					providers: [MockAnthropicProviderState.providerDescriptor],
					unsupported_providers: [],
				};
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
		const { queryClient } = renderWithRouter(
			createMemoryRouter(
				[
					{
						path: "/ai/settings/models",
						element,
						children: [{ index: true, element: <ModelsPage /> }],
					},
				],
				{ initialEntries: ["/ai/settings/models?filter="] },
			),
		);

		await screen.findByText("Failed to load models");
		const row = await screen.findByRole("button", {
			name: /Claude Sonnet 4\.6/,
		});
		// Once nothing is fetching, a reload loop would have swapped the page
		// for the loader and refetched. Settled means one fetch from the
		// layout and one when the page mounts, with the row still mounted.
		await waitFor(() => expect(queryClient.isFetching()).toBe(0));
		expect(row.isConnected).toBe(true);
		expect(
			getChatModels.mock.calls.filter(
				([organizationId]) => organizationId === MockOrganization2.id,
			),
		).toHaveLength(2);
	});
});
