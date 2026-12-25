import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API, withDefaultFeatures } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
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
	MockNoOrganizationPermissions,
	MockOrganization2,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import OrganizationModelsLayout from "../OrganizationModelsLayout";
import {
	OrganizationModelsContext,
	organizationAIModelPath,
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
		organizations: [MockDefaultOrganization, MockOrganization2],
	}),
}));

afterEach(() => {
	vi.restoreAllMocks();
	dashboard.aibridgeEnabled = true;
});

const knownModel = getKnownModelsForProvider("openai")[0];
const [otherKnownModel] = getKnownModelsForProvider("openai").filter(
	(m) =>
		m.contextLimit !== undefined && m.contextLimit !== knownModel.contextLimit,
);

const anthropicKnownModel = getKnownModelsForProvider("anthropic")[0];

const anthropicProvider: TypesGen.ChatModelProviderDescriptor = {
	...MockChatModelProviderDescriptor,
	id: "provider-2",
	type: "anthropic",
	display_name: "Anthropic",
};

const withoutAPIKey = (
	provider: TypesGen.ChatModelProviderDescriptor,
): TypesGen.ChatModelProviderDescriptor => ({
	...provider,
	has_api_key: false,
	has_effective_api_key: false,
});

const renderPage = (
	permissions: OrganizationPermissions,
	{
		models = [],
		providers = [MockChatModelProviderDescriptor],
		search = "",
	}: {
		models?: TypesGen.ChatModel[];
		providers?: TypesGen.ChatModelProviderDescriptor[];
		search?: string;
	} = {},
) => {
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models,
		providers,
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

const selectKnownModel = async (
	user: ReturnType<typeof userEvent.setup>,
	model = knownModel,
) => {
	const field = await screen.findByRole("combobox", {
		name: /model identifier/i,
	});
	await user.tripleClick(field);
	await user.keyboard(model.modelIdentifier);
	await user.click(
		await screen.findByRole("option", {
			name: (name) => name.includes(model.modelIdentifier),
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
			const getAIModels = vi
				.spyOn(API.experimental, "getAIModels")
				.mockResolvedValue([]);
			const createAIModel = vi
				.spyOn(API.experimental, "createAIModel")
				.mockResolvedValue(MockAIModel);
			const { user } = renderPage(MockOrganizationPermissions);

			await selectKnownModel(user);
			await waitFor(() =>
				expect(getAIModels).toHaveBeenCalledWith(MockDefaultOrganization.id, {
					provider_id: MockChatModelProviderDescriptor.id,
					model: knownModel.modelIdentifier,
				}),
			);
			await user.click(screen.getByRole("button", { name: /create model/i }));

			await waitFor(() => expect(createAIModel).toHaveBeenCalled());
			expect(createAIModel.mock.calls[0][1]).toEqual({
				provider_id: MockChatModelProviderDescriptor.id,
				model: knownModel.modelIdentifier,
				display_name: knownModel.displayName,
			});
		});

		it("replaces a card's defaults when another known model is picked", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			const createAIModel = vi
				.spyOn(API.experimental, "createAIModel")
				.mockResolvedValue(MockAIModel);
			const { user } = renderPage(MockOrganizationPermissions);

			await selectKnownModel(user);
			await user.click(
				screen.getByRole("button", { name: /add configuration/i }),
			);
			await selectKnownModel(user, otherKnownModel);
			await user.click(screen.getByRole("button", { name: /create model/i }));

			await waitFor(() => expect(createAIModel).toHaveBeenCalled());
			const req = createAIModel.mock.calls[0][1];
			expect(req.model).toBe(otherKnownModel.modelIdentifier);
			expect(req.display_name).toBe(otherKnownModel.displayName);
			expect(req.coder_agents_configurations?.[0].context_limit).toBe(
				otherKnownModel.contextLimit,
			);
		});

		it("clears a known model's defaults when a custom identifier replaces it", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			const { user } = renderPage(MockOrganizationPermissions);

			await selectKnownModel(user);
			await user.click(
				screen.getByRole("button", { name: /add configuration/i }),
			);
			await user.tripleClick(
				screen.getByRole("combobox", { name: /model identifier/i }),
			);
			await user.keyboard("my-custom-model");
			await user.click(document.body);

			await waitFor(() =>
				expect(screen.getAllByLabelText(/display name/i)[0]).toHaveValue(""),
			);
			expect(screen.getByLabelText(/context limit/i)).toHaveValue("");
		});

		it("names the model after a known model picked after a provider switch", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			const { user } = renderPage(MockOrganizationPermissions, {
				providers: [MockChatModelProviderDescriptor, anthropicProvider],
				search: `?provider=${anthropicProvider.id}`,
			});

			await selectKnownModel(user, anthropicKnownModel);
			await user.click(screen.getByRole("combobox", { name: /provider/i }));
			await user.click(await screen.findByRole("option", { name: /openai/i }));
			await screen.findByRole("heading", { name: /add an openai model/i });
			await selectKnownModel(user);

			await waitFor(() =>
				expect(screen.getByLabelText(/display name/i)).toHaveValue(
					knownModel.displayName,
				),
			);
		});

		it("creates a model without configurations on a provider without an API key", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			const createAIModel = vi
				.spyOn(API.experimental, "createAIModel")
				.mockResolvedValue(MockAIModel);
			const { user } = renderPage(MockOrganizationPermissions, {
				providers: [withoutAPIKey(MockChatModelProviderDescriptor)],
				search: `?provider=${MockChatModelProviderDescriptor.id}`,
			});

			await selectKnownModel(user);
			await user.click(screen.getByRole("button", { name: /create model/i }));

			await waitFor(() => expect(createAIModel).toHaveBeenCalled());
			expect(
				createAIModel.mock.calls[0][1].coder_agents_configurations,
			).toBeUndefined();
		});

		it("blocks saving cards after a switch to a provider without an API key", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			const { user } = renderPage(MockOrganizationPermissions, {
				providers: [
					MockChatModelProviderDescriptor,
					withoutAPIKey(anthropicProvider),
				],
			});

			await selectKnownModel(user);
			await user.click(
				screen.getByRole("button", { name: /add configuration/i }),
			);
			expect(screen.getByLabelText(/context limit/i)).not.toHaveValue("");
			await user.click(screen.getByRole("combobox", { name: /provider/i }));
			await user.click(
				await screen.findByRole("option", { name: /anthropic/i }),
			);

			await screen.findByText(/set an api key for this provider/i);
			expect(screen.getByLabelText(/context limit/i)).toHaveValue("");
			expect(
				screen.queryByRole("button", { name: /add configuration/i }),
			).not.toBeInTheDocument();
			expect(
				screen.getByRole("button", { name: /create model/i }),
			).toBeDisabled();
		});

		it("blocks creating a model that already exists and links to it", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([
				MockAIModel,
			]);
			const createAIModel = vi.spyOn(API.experimental, "createAIModel");
			const { user, router } = renderPage(MockOrganizationPermissions);

			await selectKnownModel(user);
			await screen.findByText(/already exists in/i);
			await user.click(screen.getByRole("button", { name: /create model/i }));
			expect(createAIModel).not.toHaveBeenCalled();

			// The typed identifier is unsaved, so leaving asks first.
			await user.click(screen.getByRole("link", { name: /view model/i }));
			await user.click(await screen.findByRole("button", { name: "Leave" }));
			const { pathname, search } = router.state.location;
			expect(`${pathname}${search}`).toBe(
				organizationAIModelPath(MockDefaultOrganization, MockAIModel.id),
			);
		});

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

		it("creates a model without the Coder Agents permission", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			const createAIModel = vi
				.spyOn(API.experimental, "createAIModel")
				.mockResolvedValue(MockAIModel);
			const { user } = renderPage({
				...MockOrganizationPermissions,
				createChatModelConfigs: false,
			});

			await selectKnownModel(user);
			await screen.findByText(/can't create coder agents configurations/i);
			expect(
				screen.queryByRole("button", { name: /add configuration/i }),
			).not.toBeInTheDocument();
			await user.click(screen.getByRole("button", { name: /create model/i }));

			await waitFor(() => expect(createAIModel).toHaveBeenCalled());
		});

		it("hides the price without the permission to set it", async () => {
			vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
			renderPage({ ...MockOrganizationPermissions, editAIModelConfigs: false });

			await screen.findByRole("button", { name: /create model/i });
			expect(screen.queryByText(/cost estimate/i)).not.toBeInTheDocument();
		});

		describe("after an organization switch", () => {
			const aiGovernanceOnly: OrganizationPermissions = {
				...MockNoOrganizationPermissions,
				viewAIModelConfigs: true,
				createAIModelConfigs: true,
			};
			/** The page shows the Coder Agents form in this organization. */
			const coderAgentsOnly: OrganizationPermissions = {
				...MockOrganizationPermissions,
				createAIModelConfigs: false,
			};

			/**
			 * Renders the page under the real layout, which reads `?org=`. A
			 * duplicate's source model is in the starting organization only.
			 */
			const renderInLayout = (
				permissionsByOrganization: Record<string, OrganizationPermissions>,
				organization: TypesGen.Organization,
				duplicate?: TypesGen.ChatModel,
			) => {
				vi.spyOn(API, "checkAuthorization").mockImplementation(
					async ({ checks }) =>
						Object.fromEntries(
							Object.keys(checks).map((key) => {
								const [organizationId, permission] = key.split(".");
								return [
									key,
									Boolean(
										permissionsByOrganization[organizationId]?.[
											permission as keyof OrganizationPermissions
										],
									),
								];
							}),
						),
				);
				vi.spyOn(API.experimental, "getChatModels").mockImplementation(
					async (organizationId) => ({
						models:
							duplicate && organizationId === organization.id
								? [duplicate]
								: [],
						providers: [MockChatModelProviderDescriptor],
						unsupported_providers: [],
					}),
				);
				vi.spyOn(API.experimental, "getAIModelPrices").mockResolvedValue([]);
				vi.spyOn(API.experimental, "getAIModels").mockResolvedValue([]);
				const { router } = renderWithRouter(
					createMemoryRouter(
						[
							{
								path: "/ai/settings/models",
								element: <OrganizationModelsLayout />,
								children: [{ path: "add", element: <AddModelPage /> }],
							},
						],
						{
							initialEntries: [
								`/ai/settings/models/add?org=${organization.name}${
									duplicate ? `&duplicate=${duplicate.id}` : ""
								}`,
							],
						},
					),
				);
				return { user: userEvent.setup(), router };
			};

			const switchOrganization = async (
				user: ReturnType<typeof userEvent.setup>,
				organization: TypesGen.Organization,
			) => {
				await user.click(
					await screen.findByTestId("organization-autocomplete"),
				);
				await user.click(
					await screen.findByRole("option", {
						name: new RegExp(`${organization.display_name}$`),
					}),
				);
				await waitFor(() =>
					expect(
						screen.getByTestId("organization-autocomplete"),
					).toHaveTextContent(new RegExp(`${organization.display_name}$`)),
				);
			};

			/** Picks the model, types an input price and adds a card. */
			const fillForm = async (user: ReturnType<typeof userEvent.setup>) => {
				await selectKnownModel(user);
				await user.type(screen.getByLabelText(/^input$/i), "1");
				await user.click(
					screen.getByRole("button", { name: /add configuration/i }),
				);
			};

			it("keeps everything the admin typed when both organizations allow it", async () => {
				const createAIModel = vi
					.spyOn(API.experimental, "createAIModel")
					.mockResolvedValue(MockAIModel);
				const { user } = renderInLayout(
					{
						[MockDefaultOrganization.id]: MockOrganizationPermissions,
						[MockOrganization2.id]: MockOrganizationPermissions,
					},
					MockDefaultOrganization,
				);

				await fillForm(user);
				await switchOrganization(user, MockOrganization2);
				await user.click(screen.getByRole("button", { name: /create model/i }));

				await waitFor(() => expect(createAIModel).toHaveBeenCalled());
				const [organizationId, req] = createAIModel.mock.calls[0];
				expect(organizationId).toBe(MockOrganization2.id);
				expect(req.model).toBe(knownModel.modelIdentifier);
				expect(req.price?.input_price).toBeDefined();
				expect(req.coder_agents_configurations).toHaveLength(1);
			});

			it("leaves out the price and cards after going back to an organization that hides them", async () => {
				const createAIModel = vi
					.spyOn(API.experimental, "createAIModel")
					.mockResolvedValue(MockAIModel);
				const { user, router } = renderInLayout(
					{
						[MockDefaultOrganization.id]: MockOrganizationPermissions,
						[MockOrganization2.id]: aiGovernanceOnly,
					},
					MockOrganization2,
				);

				await switchOrganization(user, MockDefaultOrganization);
				await screen.findByText(/cost estimate/i);
				await fillForm(user);
				await router.navigate(-1);
				await waitFor(() =>
					expect(screen.queryByText(/cost estimate/i)).not.toBeInTheDocument(),
				);
				await user.click(screen.getByRole("button", { name: /create model/i }));

				await waitFor(() => expect(createAIModel).toHaveBeenCalled());
				const [organizationId, req] = createAIModel.mock.calls[0];
				expect(organizationId).toBe(MockOrganization2.id);
				expect(req.model).toBe(knownModel.modelIdentifier);
				expect(req.price).toBeUndefined();
				expect(req.coder_agents_configurations).toBeUndefined();
			});

			it("doesn't offer an organization where only the other form can save", async () => {
				renderInLayout(
					{
						[MockDefaultOrganization.id]: MockOrganizationPermissions,
						[MockOrganization2.id]: coderAgentsOnly,
					},
					MockDefaultOrganization,
				);

				await screen.findByRole("button", { name: /create model/i });
				expect(
					screen.queryByTestId("organization-autocomplete"),
				).not.toBeInTheDocument();
			});

			it("doesn't offer the Coder Agents form an organization that shows the new form", async () => {
				renderInLayout(
					{
						[MockDefaultOrganization.id]: coderAgentsOnly,
						[MockOrganization2.id]: MockOrganizationPermissions,
					},
					MockDefaultOrganization,
				);

				await screen.findByRole("button", { name: /add model/i });
				expect(
					screen.queryByTestId("organization-autocomplete"),
				).not.toBeInTheDocument();
			});

			it("asks before going back to an organization that shows the other form", async () => {
				const { user, router } = renderInLayout(
					{
						[MockDefaultOrganization.id]: MockOrganizationPermissions,
						[MockOrganization2.id]: coderAgentsOnly,
					},
					MockOrganization2,
				);
				await screen.findByRole("button", { name: /add model/i });
				await router.navigate(
					`/ai/settings/models/add?org=${MockDefaultOrganization.name}`,
				);
				await screen.findByText(/cost estimate/i);
				await waitFor(() =>
					expect(
						screen.queryByRole("button", { name: /add model/i }),
					).not.toBeInTheDocument(),
				);
				await fillForm(user);

				await router.navigate(-1);

				expect(await screen.findByText("Unsaved changes")).toBeInTheDocument();
				expect(router.state.location.search).toBe(
					`?org=${MockDefaultOrganization.name}`,
				);
			});

			it("asks before the Coder Agents form goes back to an organization that shows the new form", async () => {
				const { user, router } = renderInLayout(
					{
						[MockDefaultOrganization.id]: MockOrganizationPermissions,
						[MockOrganization2.id]: coderAgentsOnly,
					},
					MockDefaultOrganization,
				);
				await screen.findByText(/cost estimate/i);
				await router.navigate(
					`/ai/settings/models/add?org=${MockOrganization2.name}`,
				);
				await screen.findByRole("button", { name: /add model/i });
				await waitFor(() =>
					expect(
						screen.queryByRole("button", { name: /create model/i }),
					).not.toBeInTheDocument(),
				);
				await selectKnownModel(user);

				await router.navigate(-1);

				expect(await screen.findByText("Unsaved changes")).toBeInTheDocument();
				expect(router.state.location.search).toBe(
					`?org=${MockOrganization2.name}`,
				);
			});

			it("asks before leaving the organization of the model being duplicated", async () => {
				const { user, router } = renderInLayout(
					{
						[MockDefaultOrganization.id]: MockOrganizationPermissions,
						[MockOrganization2.id]: MockOrganizationPermissions,
					},
					MockDefaultOrganization,
					MockChatModel,
				);
				await user.type(await screen.findByLabelText(/display name/i), " copy");
				expect(
					screen.queryByTestId("organization-autocomplete"),
				).not.toBeInTheDocument();

				await router.navigate(
					`/ai/settings/models/add?org=${MockOrganization2.name}&duplicate=${MockChatModel.id}`,
				);

				expect(await screen.findByText("Unsaved changes")).toBeInTheDocument();
			});

			it("saves without a card that an organization switch hid, even an invalid one", async () => {
				const createAIModel = vi
					.spyOn(API.experimental, "createAIModel")
					.mockResolvedValue(MockAIModel);
				const { user } = renderInLayout(
					{
						[MockDefaultOrganization.id]: MockOrganizationPermissions,
						[MockOrganization2.id]: aiGovernanceOnly,
					},
					MockDefaultOrganization,
				);

				await fillForm(user);
				await user.clear(screen.getByLabelText(/context limit/i));
				await switchOrganization(user, MockOrganization2);
				await waitFor(() =>
					expect(screen.queryByText(/cost estimate/i)).not.toBeInTheDocument(),
				);
				await user.click(screen.getByRole("button", { name: /create model/i }));

				await waitFor(() => expect(createAIModel).toHaveBeenCalled());
				expect(
					createAIModel.mock.calls[0][1].coder_agents_configurations,
				).toBeUndefined();
			});
		});
		it("saves a duplicate as a Coder Agents configuration", async () => {
			const createAIModel = vi.spyOn(API.experimental, "createAIModel");
			const createChatModel = vi
				.spyOn(API.experimental, "createChatModel")
				.mockResolvedValue(MockChatModel);
			const { user } = renderPage(MockOrganizationPermissions, {
				models: [MockChatModel],
				search: `?duplicate=${MockChatModel.id}`,
			});

			await user.click(
				await screen.findByRole("button", { name: /create duplicate/i }),
			);

			await waitFor(() => expect(createChatModel).toHaveBeenCalled());
			expect(createAIModel).not.toHaveBeenCalled();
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
