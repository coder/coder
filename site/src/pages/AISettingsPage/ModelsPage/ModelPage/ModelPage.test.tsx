import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { OrganizationModelsContext } from "../organizationModels";
import {
	MockOpenAIProviderState,
	mockAIModel,
	mockAIModelOrgPrice,
	mockAIModelWithSiteWidePrice,
	mockDisabledModel,
	mockGPT5,
} from "../testFixtures";
import ModelPage from "./ModelPage";

const renderModelPage = () => {
	const element = (
		<OrganizationModelsContext.Provider
			value={{
				organization: MockDefaultOrganization,
				accessibleOrganizations: [MockDefaultOrganization],
				permissions: MockOrganizationPermissions,
				permissionsByOrganization: {
					[MockDefaultOrganization.id]: MockOrganizationPermissions,
				},
				requestedOrganizationDenied: false,
			}}
		>
			<ModelPage />
		</OrganizationModelsContext.Provider>
	);
	return renderWithRouter(
		createMemoryRouter(
			[{ path: "/ai/settings/models/governance/:aiModelId", element }],
			{ initialEntries: [`/ai/settings/models/governance/${mockAIModel.id}`] },
		),
	);
};

beforeEach(() => {
	vi.spyOn(API.experimental, "getAIModel").mockResolvedValue(mockAIModel);
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [mockGPT5],
		providers: [MockOpenAIProviderState.providerDescriptor],
		unsupported_providers: [],
	});
});

afterEach(() => {
	vi.restoreAllMocks();
});

describe("ModelPage", () => {
	it("saves the organization price for this model", async () => {
		vi.spyOn(API.experimental, "setAIModelOrgPrice").mockImplementation(
			async (_organizationId, _modelId, price) => ({
				...mockAIModel,
				org_price: price,
			}),
		);
		const user = userEvent.setup();
		renderModelPage();

		const input = await screen.findByLabelText("Input");
		await user.clear(input);
		await user.type(input, "2");
		await user.click(screen.getByRole("button", { name: "Save price" }));

		await waitFor(() =>
			expect(API.experimental.setAIModelOrgPrice).toHaveBeenCalledWith(
				MockDefaultOrganization.id,
				mockAIModel.id,
				{ ...mockAIModelOrgPrice, input_price: 2_000_000 },
			),
		);
	});

	it("removes the organization price for this model", async () => {
		vi.spyOn(API.experimental, "deleteAIModelOrgPrice").mockResolvedValue(
			mockAIModelWithSiteWidePrice,
		);
		const user = userEvent.setup();
		renderModelPage();

		await user.clear(await screen.findByLabelText("Input"));
		await user.click(
			screen.getByRole("button", { name: "Remove organization price" }),
		);

		await waitFor(() =>
			expect(API.experimental.deleteAIModelOrgPrice).toHaveBeenCalledWith(
				MockDefaultOrganization.id,
				mockAIModel.id,
			),
		);
	});

	it("saves a configuration and then refetches the model", async () => {
		vi.spyOn(API.experimental, "updateChatModel").mockResolvedValue({
			...mockDisabledModel,
			display_name: "GPT-5 fast",
		});
		const user = userEvent.setup();
		renderModelPage();

		await user.click(
			await screen.findByRole("button", { name: "GPT-5 (low effort)" }),
		);
		const form = screen.getByRole("form", { name: "GPT-5 (low effort)" });
		const displayName = within(form).getByLabelText("Display name");
		await user.clear(displayName);
		await user.type(displayName, "GPT-5 fast");
		await user.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);

		await waitFor(() =>
			expect(API.experimental.getAIModel).toHaveBeenCalledTimes(2),
		);
		expect(API.experimental.updateChatModel).toHaveBeenCalledWith(
			MockDefaultOrganization.id,
			mockDisabledModel.id,
			expect.objectContaining({ display_name: "GPT-5 fast" }),
		);
	});
});
