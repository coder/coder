import { waitFor } from "@testing-library/react";
import { createMemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { OrganizationPermissions } from "#/modules/permissions/organizations";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { pageTitle } from "#/utils/page";
import { OrganizationModelsContext } from "../organizationModels";
import {
	MockOpenAIProviderState,
	mockAIModel,
	mockGPT5,
} from "../testFixtures";
import UpdateModelPage from "./UpdateModelPage";

const renderUpdateModelPage = (permissions: OrganizationPermissions) => {
	const element = (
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
	);
	return renderWithRouter(
		createMemoryRouter(
			[
				{ path: "/ai/settings/models/:modelId", element },
				{
					path: "/ai/settings/models/governance/:aiModelId",
					element: <div>AI Governance model page</div>,
				},
			],
			{ initialEntries: [`/ai/settings/models/${mockGPT5.id}`] },
		),
	);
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
	it("sends users who can read AI Governance models to the model's page", async () => {
		const { router } = renderUpdateModelPage(MockOrganizationPermissions);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/ai/settings/models/governance/${mockAIModel.id}`,
			),
		);
		expect(new URLSearchParams(router.state.location.search).get("org")).toBe(
			MockDefaultOrganization.name,
		);
	});

	it("keeps the configuration page for users who can't read AI Governance models", async () => {
		const { router } = renderUpdateModelPage({
			...MockOrganizationPermissions,
			viewAIModelConfigs: false,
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
