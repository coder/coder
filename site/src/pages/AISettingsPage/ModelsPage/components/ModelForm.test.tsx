import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import { getKnownModelsForProvider } from "#/modules/aiModels/knownModels/catalog";
import {
	MockGPT5BelowThresholdModelPrice,
	MockGPT5ModelPrice,
} from "#/testHelpers/chatModels";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { render, renderWithRouter } from "#/testHelpers/renderHelpers";
import { OrganizationModelsContext } from "../organizationModels";
import {
	MockAnthropicProviderState,
	MockOpenAIProviderState,
	mockGPT5,
	mockGPT5WithAcceptedEfforts,
} from "../testFixtures";
import { ModelForm } from "./ModelForm";
import * as stories from "./ModelForm.stories";

const {
	Add,
	ReplaceDefaultWarning,
	AddHidesDisabledProviders,
	CostEstimateBelowThresholdPrice,
	CostEstimateFromLivePriceBook,
	CostEstimateCatalogOnlyWhenNotEntitled,
	CostEstimateError,
} = composeStories(stories);

afterEach(() => {
	vi.restoreAllMocks();
});

const renderEditForm = (editingModel: TypesGen.ChatModel) => {
	const onUpdateModel = vi.fn(
		async (
			_modelId: string,
			_req: TypesGen.UpdateChatModelRequest,
		): Promise<unknown> => undefined,
	);
	const path = `/ai/settings/models/${editingModel.id}`;
	renderWithRouter(
		createMemoryRouter(
			[
				{
					path,
					element: (
						<OrganizationModelsContext.Provider
							value={{
								organization: MockDefaultOrganization,
								accessibleOrganizations: [MockDefaultOrganization],
								permissions: MockOrganizationPermissions,
								requestedOrganizationDenied: false,
							}}
						>
							<ModelForm
								editingModel={editingModel}
								providerStates={[
									MockOpenAIProviderState,
									MockAnthropicProviderState,
								]}
								selectedProviderState={MockOpenAIProviderState}
								onProviderChange={vi.fn()}
								isSaving={false}
								isDeleting={false}
								onCreateModel={vi.fn(async () => undefined)}
								onUpdateModel={onUpdateModel}
							/>
						</OrganizationModelsContext.Provider>
					),
				},
			],
			{ initialEntries: [path] },
		),
	);
	return onUpdateModel;
};

describe("ModelForm", () => {
	it("blocks edits to blocked domains while allowed domains are set", async () => {
		const user = userEvent.setup();
		render(<Add selectedProviderState={MockAnthropicProviderState} />);
		await user.click(
			screen.getByRole("button", { name: /provider configuration/i }),
		);
		const webSearch = screen.getByRole("radiogroup", {
			name: /web search enabled/i,
		});
		await user.click(within(webSearch).getByRole("radio", { name: "On" }));
		const allowed = await screen.findByLabelText(/allowed domains/i);
		const blocked = screen.getByLabelText(/blocked domains/i);
		await user.type(allowed, "example.com");
		await user.type(blocked, "other.example");
		expect(blocked).toHaveValue("");

		await user.clear(allowed);
		await user.type(blocked, "other.example");
		expect(blocked).toHaveValue("other.example");
	});

	it("does not create a model until its required fields are entered", async () => {
		const user = userEvent.setup();
		const onCreateModel = vi.fn(async () => undefined);
		render(<Add onCreateModel={onCreateModel} />);
		const submit = screen.getByRole("button", { name: /add model/i });
		expect(submit).toBeDisabled();
		await user.click(submit);
		expect(onCreateModel).not.toHaveBeenCalled();

		await user.type(screen.getByLabelText(/model identifier/i), "gpt-5");
		await user.type(screen.getByLabelText(/context limit/i), "200000");
		await user.click(submit);
		await waitFor(() =>
			expect(onCreateModel).toHaveBeenCalledExactlyOnceWith(
				expect.objectContaining({ model: "gpt-5", context_limit: 200000 }),
			),
		);
	});

	it("allows selecting a different provider while editing", async () => {
		const user = userEvent.setup();
		const onProviderChange = vi.fn();
		render(<Add editingModel={mockGPT5} onProviderChange={onProviderChange} />);
		await user.click(screen.getByRole("combobox", { name: /provider/i }));
		await user.click(await screen.findByRole("option", { name: /anthropic/i }));
		expect(onProviderChange).toHaveBeenCalledExactlyOnceWith(
			MockAnthropicProviderState.key,
		);
	});

	it("applies a picked known model's defaults to the new model", async () => {
		const knownModel = getKnownModelsForProvider("anthropic").find(
			(model) => model.contextLimit !== undefined,
		);
		if (!knownModel) {
			throw new Error(
				"Expected an Anthropic known model with a context limit.",
			);
		}
		const onCreateModel = vi.fn(
			async (_req: TypesGen.CreateChatModelRequest): Promise<unknown> =>
				undefined,
		);
		render(
			<Add
				providerStates={[MockAnthropicProviderState]}
				selectedProviderState={MockAnthropicProviderState}
				onCreateModel={onCreateModel}
			/>,
		);
		const user = userEvent.setup();

		await user.click(
			screen.getByRole("combobox", { name: /model identifier/i }),
		);
		await user.keyboard(knownModel.modelIdentifier);
		await user.click(
			await screen.findByRole("option", {
				name: (name) => name.includes(knownModel.modelIdentifier),
			}),
		);
		await user.click(screen.getByRole("button", { name: /add model/i }));

		await waitFor(() =>
			expect(onCreateModel).toHaveBeenCalledWith(
				expect.objectContaining({
					model: knownModel.modelIdentifier,
					display_name: knownModel.displayName,
					context_limit: knownModel.contextLimit,
				}),
			),
		);
	});

	it("submits a selected OpenAI reasoning mode", async () => {
		const onUpdateModel = renderEditForm(mockGPT5);
		const user = userEvent.setup();

		await user.click(
			screen.getByRole("button", { name: /provider configuration/i }),
		);
		await user.click(screen.getByRole("combobox", { name: /reasoning mode/i }));
		await user.click(await screen.findByRole("option", { name: "Pro" }));
		await user.click(screen.getByRole("button", { name: /update model/i }));

		await waitFor(() =>
			expect(onUpdateModel).toHaveBeenCalledWith(
				mockGPT5.id,
				expect.objectContaining({
					model_config: {
						provider_options: { openai: { reasoning_mode: "pro" } },
					},
				}),
			),
		);
	});

	it("saves the accepted reasoning efforts lowest first, whatever order they were picked in", async () => {
		const onUpdateModel = renderEditForm(mockGPT5);
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: /advanced/i }));
		await user.click(
			screen.getByRole("combobox", { name: /accepted reasoning efforts/i }),
		);
		await user.click(await screen.findByRole("option", { name: "High" }));
		await user.click(await screen.findByRole("option", { name: "Low" }));
		await user.click(screen.getByRole("button", { name: /update model/i }));

		await waitFor(() =>
			expect(onUpdateModel).toHaveBeenCalledWith(
				mockGPT5.id,
				expect.objectContaining({
					model_config: {
						capabilities: { reasoning_efforts: ["low", "high"] },
					},
				}),
			),
		);
	});

	it("prompts before replacing an existing default model and submits only after confirming", async () => {
		const user = userEvent.setup();
		const onCreateModel = vi.fn(async () => undefined);
		render(<ReplaceDefaultWarning onCreateModel={onCreateModel} />);

		await user.type(screen.getByLabelText(/model identifier/i), "gpt-5-mini");
		await user.type(screen.getByLabelText(/context limit/i), "200000");
		await user.click(
			screen.getByRole("checkbox", {
				name: /set as coder agents default model/i,
			}),
		);
		await user.click(screen.getByRole("button", { name: /add model/i }));

		const confirm = await screen.findByRole("button", { name: /^confirm$/i });
		expect(onCreateModel).not.toHaveBeenCalled();

		await user.click(confirm);
		await waitFor(() =>
			expect(onCreateModel).toHaveBeenCalledWith(
				expect.objectContaining({ is_default: true }),
			),
		);
	});

	it("keeps the stored accepted reasoning efforts that the admin does not remove", async () => {
		const onUpdateModel = renderEditForm(mockGPT5WithAcceptedEfforts);
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: /advanced/i }));
		await user.click(screen.getByRole("button", { name: "Remove Medium" }));
		await user.click(screen.getByRole("button", { name: /update model/i }));

		await waitFor(() =>
			expect(onUpdateModel).toHaveBeenCalledWith(
				mockGPT5.id,
				expect.objectContaining({
					model_config: {
						capabilities: { reasoning_efforts: ["low", "high"] },
					},
				}),
			),
		);
	});

	it("still saves the accepted reasoning efforts while Reasoning is Off", async () => {
		const onUpdateModel = renderEditForm(mockGPT5WithAcceptedEfforts);
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: /advanced/i }));
		await user.click(
			within(screen.getByRole("radiogroup", { name: "Reasoning" })).getByRole(
				"radio",
				{ name: "Off" },
			),
		);
		await user.click(screen.getByRole("button", { name: /update model/i }));

		await waitFor(() =>
			expect(onUpdateModel).toHaveBeenCalledWith(
				mockGPT5.id,
				expect.objectContaining({
					model_config: {
						capabilities: {
							reasoning: false,
							reasoning_efforts: ["low", "medium", "high"],
						},
					},
				}),
			),
		);
	});

	it("skips disabled providers when selecting the last provider by keyboard", async () => {
		const user = userEvent.setup();
		const onProviderChange = vi.fn();
		render(<AddHidesDisabledProviders onProviderChange={onProviderChange} />);

		await user.click(screen.getByRole("combobox", { name: /provider/i }));
		expect(screen.getByRole("option", { name: "OpenAI" })).toHaveFocus();
		await user.keyboard("{End}");
		await waitFor(() =>
			expect(screen.getByRole("option", { name: "Anthropic" })).toHaveFocus(),
		);
		await user.keyboard("{Enter}");
		expect(onProviderChange).toHaveBeenCalledWith(
			MockAnthropicProviderState.key,
		);
	});

	it("submits both default and maximum Anthropic reasoning efforts", async () => {
		const user = userEvent.setup();
		const onCreateModel = vi.fn(async () => undefined);
		render(
			<Add
				selectedProviderState={MockAnthropicProviderState}
				onCreateModel={onCreateModel}
			/>,
		);

		await user.click(
			screen.getByRole("button", { name: /provider configuration/i }),
		);
		await user.type(
			screen.getByLabelText(/model identifier/i),
			"custom-claude",
		);
		await user.type(screen.getByLabelText(/context limit/i), "200000");

		await user.click(
			screen.getByRole("combobox", { name: /default reasoning effort/i }),
		);
		await user.click(await screen.findByRole("option", { name: "Medium" }));
		await user.click(
			screen.getByRole("combobox", { name: /max reasoning effort/i }),
		);
		await user.click(await screen.findByRole("option", { name: "Max" }));

		await user.click(screen.getByRole("button", { name: /add model/i }));
		await waitFor(() =>
			expect(onCreateModel).toHaveBeenCalledWith(
				expect.objectContaining({
					model_config: expect.objectContaining({
						reasoning_effort: { default: "medium", max: "max" },
					}),
				}),
			),
		);
	});

	it("saves no accepted reasoning efforts once the admin clears them", async () => {
		const onUpdateModel = renderEditForm(mockGPT5WithAcceptedEfforts);
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: /advanced/i }));
		await user.click(screen.getByRole("button", { name: "Clear all" }));
		await user.click(screen.getByRole("button", { name: /update model/i }));

		await waitFor(() =>
			expect(onUpdateModel).toHaveBeenCalledWith(
				mockGPT5.id,
				expect.objectContaining({ model_config: {} }),
			),
		);
	});

	it("exposes accessible threshold description for prices below $0.0001", async () => {
		vi.spyOn(API.experimental, "getAIModelPrices").mockResolvedValue([
			MockGPT5BelowThresholdModelPrice,
		]);
		const user = userEvent.setup();
		render(<CostEstimateBelowThresholdPrice />);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));

		const inputField = await screen.findByLabelText(/^input$/i);
		expect(inputField).toHaveValue("0.0001");
		expect(inputField).toHaveAccessibleDescription(
			"less than $0.0001 USD per million tokens",
		);
	});

	it("requests live pricing for the committed catalog model after debounce", async () => {
		const getPrices = vi
			.spyOn(API.experimental, "getAIModelPrices")
			.mockResolvedValue([]);
		const user = userEvent.setup();
		render(<Add selectedProviderState={MockAnthropicProviderState} />);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));
		await user.type(screen.getByLabelText(/model identifier/i), "claude-haiku");
		await user.click(
			await screen.findByRole("option", { name: /claude haiku 4\.5/i }),
		);

		expect(getPrices).not.toHaveBeenCalled();
		await waitFor(() =>
			expect(getPrices).toHaveBeenCalledWith({
				provider: "anthropic",
				model: "claude-haiku-4-5",
			}),
		);
		expect(getPrices).toHaveBeenCalledOnce();
		expect(await screen.findByLabelText(/^input$/i)).toHaveValue("1");
	});

	it("removes stale live prices from keyboard navigation when clearing the model identifier", async () => {
		vi.spyOn(API.experimental, "getAIModelPrices").mockResolvedValue([
			MockGPT5ModelPrice,
		]);
		const user = userEvent.setup();
		render(<CostEstimateFromLivePriceBook />);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));
		const price = await screen.findByLabelText(/^input$/i);
		expect(price).toHaveValue("1.25");
		const docs = screen.getByRole("link", { name: /configure model prices/i });
		docs.focus();
		await user.tab();
		expect(price).toHaveFocus();

		await user.clear(screen.getByLabelText(/model identifier/i));
		docs.focus();
		await user.tab();
		expect(
			screen.getByRole("button", { name: /provider configuration/i }),
		).toHaveFocus();
	});

	it("updates catalog prices immediately without live requests when unentitled", async () => {
		const getPrices = vi
			.spyOn(API.experimental, "getAIModelPrices")
			.mockResolvedValue([]);
		const user = userEvent.setup();
		render(<CostEstimateCatalogOnlyWhenNotEntitled />);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));
		const modelInput = screen.getByLabelText(/model identifier/i);
		await user.clear(modelInput);
		await user.type(modelInput, "claude-haiku-4-5");

		expect(screen.getByLabelText(/^input$/i)).toHaveValue("1");

		expect(getPrices).not.toHaveBeenCalled();
	});

	it("recovers from a failed live price lookup after changing the model", async () => {
		const getPrices = vi
			.spyOn(API.experimental, "getAIModelPrices")
			.mockRejectedValueOnce(new Error("request failed"))
			.mockResolvedValue([]);
		const user = userEvent.setup();
		render(<CostEstimateError />);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));
		await screen.findByText("Couldn't load pricing.");

		const modelInput = screen.getByLabelText(/model identifier/i);
		await user.clear(modelInput);
		await user.type(modelInput, "claude-haiku-4-5");
		await waitFor(() =>
			expect(getPrices).toHaveBeenLastCalledWith({
				provider: "anthropic",
				model: "claude-haiku-4-5",
			}),
		);
		expect(await screen.findByLabelText(/^input$/i)).toHaveValue("1");
	});
});
