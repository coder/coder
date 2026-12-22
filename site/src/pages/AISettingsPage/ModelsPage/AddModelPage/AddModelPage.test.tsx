import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API, withDefaultFeatures } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { getKnownModelsForProvider } from "#/modules/aiModels/knownModels/catalog";
import type { OrganizationPermissions } from "#/modules/permissions/organizations";
import {
	MockAIModel,
	MockChatModel,
	MockChatModelProviderDescriptor,
} from "#/testHelpers/chatModels";
import {
	MockDefaultOrganization,
	MockEntitlements,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import {
	OrganizationModelsContext,
	organizationAIModelPath,
	organizationModelPath,
} from "../organizationModels";
import AddModelPage from "./AddModelPage";

const dashboard = vi.hoisted(() => ({ aibridgeEnabled: true }));

vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		entitlements: {
			...MockEntitlements,
			has_license: true,
			features: withDefaultFeatures({
				aibridge: {
					enabled: dashboard.aibridgeEnabled,
					entitlement: dashboard.aibridgeEnabled ? "entitled" : "not_entitled",
				},
			}),
		},
	}),
}));

afterEach(() => {
	vi.restoreAllMocks();
	dashboard.aibridgeEnabled = true;
});

const knownModel = getKnownModelsForProvider("openai")[0];

const renderPage = (
	permissions: OrganizationPermissions,
	{
		models = [],
		search = "",
	}: { models?: TypesGen.ChatModel[]; search?: string } = {},
) => {
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models,
		providers: [MockChatModelProviderDescriptor],
		unsupported_providers: [],
	});
	vi.spyOn(API.experimental, "getAIModelPrices").mockResolvedValue([]);
	const path = "/ai/settings/models/add";
	const { router } = renderWithRouter(
		createMemoryRouter(
			[
				{
					path,
					element: (
						<OrganizationModelsContext.Provider
							value={{
								organization: MockDefaultOrganization,
								accessibleOrganizations: [MockDefaultOrganization],
								permissions,
								requestedOrganizationDenied: false,
							}}
						>
							<AddModelPage />
						</OrganizationModelsContext.Provider>
					),
				},
				{ path: "/ai/settings/models/:modelId", element: null },
				{
					path: "/ai/settings/models/governance/:aiModelId",
					element: null,
				},
				{ path: "/ai/settings/models", element: null },
			],
			{ initialEntries: [`${path}${search}`] },
		),
	);
	return { user: userEvent.setup(), router };
};

const selectKnownModel = async (user: ReturnType<typeof userEvent.setup>) => {
	await user.click(
		await screen.findByRole("combobox", { name: /model identifier/i }),
	);
	await user.keyboard(knownModel.modelIdentifier);
	await user.click(
		await screen.findByRole("option", {
			name: (name) => name.includes(knownModel.modelIdentifier),
		}),
	);
};

describe("AddModelPage", () => {
	describe("with the AI Governance permission", () => {
		it("creates the model with the configurations left after a removal", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			const createAIModel = vi
				.spyOn(API.experimental, "createAIModel")
				.mockResolvedValue(MockAIModel);
			const { user } = renderPage(MockOrganizationPermissions);

			await selectKnownModel(user);
			const addButton = screen.getByRole("button", {
				name: /add configuration/i,
			});
			for (const name of ["First", "Second", "Third"]) {
				await user.click(addButton);
				const nameInputs = screen.getAllByLabelText(/display name/i);
				await user.type(nameInputs[nameInputs.length - 1], name);
			}
			await user.click(
				screen.getByRole("button", { name: "Actions for Second" }),
			);
			await user.click(
				await screen.findByRole("menuitem", { name: /remove configuration/i }),
			);
			await user.click(screen.getByRole("button", { name: /create model/i }));

			await waitFor(() => expect(createAIModel).toHaveBeenCalled());
			const req = createAIModel.mock.calls[0][1];
			expect(req.model).toBe(knownModel.modelIdentifier);
			expect(
				req.coder_agents_configurations?.map((c) => c.display_name),
			).toEqual(["First", "Third"]);
		});

		it("creates a model without configurations", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			const createAIModel = vi
				.spyOn(API.experimental, "createAIModel")
				.mockResolvedValue(MockAIModel);
			const { user } = renderPage(MockOrganizationPermissions);

			await selectKnownModel(user);
			await user.click(screen.getByRole("button", { name: /create model/i }));

			await waitFor(() => expect(createAIModel).toHaveBeenCalled());
			expect(createAIModel.mock.calls[0][1]).toEqual({
				provider_id: MockChatModelProviderDescriptor.id,
				model: knownModel.modelIdentifier,
			});
		});

		it.each([
			{
				name: "an AI Governance model",
				aiModels: [MockAIModel],
				models: [],
				message: /already exists in/i,
				modelPath: organizationAIModelPath(
					MockDefaultOrganization,
					MockAIModel.id,
				),
			},
			{
				name: "a Coder Agents configuration",
				aiModels: [],
				models: [{ ...MockChatModel, model: knownModel.modelIdentifier }],
				message: /coder agents already uses this model/i,
				modelPath: organizationModelPath(
					MockDefaultOrganization,
					MockChatModel.id,
				),
			},
		])(
			"blocks creating a model that has $name and links to it",
			async ({ aiModels, models, message, modelPath }) => {
				vi.spyOn(API.experimental, "getAIModels").mockResolvedValue(aiModels);
				const createAIModel = vi.spyOn(API.experimental, "createAIModel");
				const { user, router } = renderPage(MockOrganizationPermissions, {
					models,
				});

				await selectKnownModel(user);
				await screen.findByText(message);
				await user.click(screen.getByRole("button", { name: /create model/i }));
				expect(createAIModel).not.toHaveBeenCalled();

				// The typed identifier is unsaved, so leaving asks first.
				await user.click(screen.getByRole("link", { name: /view model/i }));
				await user.click(await screen.findByRole("button", { name: "Leave" }));
				const { pathname, search } = router.state.location;
				expect(`${pathname}${search}`).toBe(modelPath);
			},
		);

		it("refreshes the lookup after the server rejects the model", async () => {
			const getAIModels = vi
				.spyOn(API.experimental, "getAIModels")
				.mockResolvedValue([]);
			vi.spyOn(API.experimental, "createAIModel").mockRejectedValue(
				new Error("conflict"),
			);
			const { user } = renderPage(MockOrganizationPermissions);

			await selectKnownModel(user);
			await waitFor(() => expect(getAIModels).toHaveBeenCalledTimes(1));
			await user.click(screen.getByRole("button", { name: /create model/i }));

			await waitFor(() => expect(getAIModels).toHaveBeenCalledTimes(2));
		});

		it("warns when a duplicate can't be set as the default", async () => {
			vi.spyOn(API.experimental, "createAIModel").mockResolvedValue(
				MockAIModel,
			);
			vi.spyOn(API.experimental, "updateChatModel").mockRejectedValue(
				new Error("default failed"),
			);
			const warning = vi.spyOn(toast, "warning");
			const success = vi.spyOn(toast, "success");
			const { user } = renderPage(MockOrganizationPermissions, {
				models: [MockChatModel],
				search: `?duplicate=${MockChatModel.id}`,
			});

			await user.click(
				await screen.findByRole("checkbox", {
					name: /set as coder agents default model/i,
				}),
			);
			await user.click(
				screen.getByRole("button", { name: /create duplicate/i }),
			);

			await waitFor(() => expect(warning).toHaveBeenCalled());
			expect(success).not.toHaveBeenCalled();
		});
	});

	it.each([
		{
			name: "without the AI Governance permission",
			aibridgeEnabled: true,
			permissions: {
				...MockOrganizationPermissions,
				createAIModelConfigs: false,
			},
		},
		{
			name: "without the AI Governance feature",
			aibridgeEnabled: false,
			permissions: MockOrganizationPermissions,
		},
	])(
		"creates only the Coder Agents model $name",
		async ({ aibridgeEnabled, permissions }) => {
			dashboard.aibridgeEnabled = aibridgeEnabled;
			const createAIModel = vi.spyOn(API.experimental, "createAIModel");
			const createChatModel = vi
				.spyOn(API.experimental, "createChatModel")
				.mockResolvedValue(MockChatModel);
			const { user } = renderPage(permissions);

			await selectKnownModel(user);
			await user.click(screen.getByRole("button", { name: /add model/i }));

			await waitFor(() => expect(createChatModel).toHaveBeenCalled());
			expect(createAIModel).not.toHaveBeenCalled();
		},
	);
});
