import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import {
	MockGPT5BelowThresholdModelPrice,
	MockGPT5ModelPrice,
} from "#/testHelpers/chatModels";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { OrganizationModelsContext } from "../organizationModels";
import {
	MockAnthropicProviderState,
	MockOpenAIProviderState,
	mockClaude,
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

let aibridgeEntitled = true;

vi.mock("#/modules/dashboard/useFeatureVisibility", () => ({
	useFeatureVisibility: () => ({ aibridge: aibridgeEntitled }),
}));

const renderModelForm = (element: React.ReactNode, modelId = "add") => {
	const path = `/ai/settings/models/${modelId}`;
	renderWithRouter(
		createMemoryRouter([{ path, element }], { initialEntries: [path] }),
	);
};

beforeEach(() => {
	aibridgeEntitled = true;
});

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
		renderModelForm(<ReplaceDefaultWarning onCreateModel={onCreateModel} />);

		await user.type(screen.getByLabelText(/model identifier/i), "gpt-5-mini");
		await user.type(screen.getByLabelText(/context limit/i), "200000");
		await user.click(
			screen.getByRole("checkbox", {
				name: /set as coder agents default model/i,
			}),
		);
		await user.click(screen.getByRole("button", { name: /add model/i }));

		await screen.findByText(/replace default model/i);
		expect(onCreateModel).not.toHaveBeenCalled();

		await user.click(screen.getByRole("button", { name: /^confirm$/i }));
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

	it("hides disabled providers and exposes exact accessible names in Add mode", async () => {
		const user = userEvent.setup();
		renderModelForm(<AddHidesDisabledProviders />);

		await user.click(screen.getByRole("combobox", { name: /provider/i }));

		await screen.findByRole("option", { name: "OpenAI" });
		await screen.findByRole("option", { name: "Anthropic" });
		expect(screen.getAllByRole("option")).toHaveLength(2);
		expect(screen.queryByRole("option", { name: /Secondary/ })).toBeNull();
	});

	it("renders Anthropic reasoning effort options in order and submits selected values", async () => {
		const user = userEvent.setup();
		const onCreateModel = vi.fn(async () => undefined);
		renderModelForm(
			<Add
				selectedProviderState={MockAnthropicProviderState}
				onCreateModel={onCreateModel}
			/>,
		);

		await user.click(
			screen.getByRole("button", { name: /provider configuration/i }),
		);
		const thinkingBudget = screen.getByLabelText(/thinking budget tokens/i);
		const maxSelect = screen.getByRole("combobox", {
			name: /max reasoning effort/i,
		});
		const defaultSelect = screen.getByRole("combobox", {
			name: /default reasoning effort/i,
		});
		expect(thinkingBudget.compareDocumentPosition(maxSelect)).toBe(
			Node.DOCUMENT_POSITION_FOLLOWING,
		);
		expect(maxSelect.compareDocumentPosition(defaultSelect)).toBe(
			Node.DOCUMENT_POSITION_FOLLOWING,
		);
		expect(defaultSelect).toHaveTextContent("Not set");
		expect(maxSelect).toHaveTextContent("Not set");

		await user.type(screen.getByLabelText(/model identifier/i), "gpt-5");
		await user.type(screen.getByLabelText(/context limit/i), "200000");

		await user.click(defaultSelect);
		for (const option of [
			"None",
			"Minimal",
			"Low",
			"Medium",
			"High",
			"Xhigh",
			"Max",
		]) {
			await screen.findByRole("option", { name: option });
		}
		await user.click(await screen.findByRole("option", { name: "Medium" }));
		await waitFor(() =>
			expect(screen.queryByRole("option", { name: "Medium" })).toBeNull(),
		);

		await user.click(maxSelect);
		await user.click(await screen.findByRole("option", { name: "Max" }));
		await waitFor(() =>
			expect(screen.queryByRole("option", { name: "Max" })).toBeNull(),
		);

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
		renderModelForm(<CostEstimateBelowThresholdPrice />, mockGPT5.id);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));

		const inputField = await screen.findByLabelText(/^input$/i);
		expect(inputField).toHaveValue("0.0001");
		expect(inputField).toHaveAccessibleDescription(
			"less than $0.0001 USD per million tokens",
		);
	});

	it("shows price loading placeholder instead of catalog price while debounce is pending", async () => {
		vi.spyOn(API.experimental, "getAIModelPrices").mockResolvedValue([]);
		const user = userEvent.setup();
		renderModelForm(<Add selectedProviderState={MockAnthropicProviderState} />);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));
		await user.type(screen.getByLabelText(/model identifier/i), "claude-haiku");
		await user.click(
			await screen.findByRole("option", { name: /claude haiku 4\.5/i }),
		);

		await screen.findByLabelText("Input price loading");
		expect(screen.queryByDisplayValue("1")).toBeNull();
	});

	it("discards stale live prices immediately when clearing the model identifier", async () => {
		vi.spyOn(API.experimental, "getAIModelPrices").mockResolvedValue([
			MockGPT5ModelPrice,
		]);
		const user = userEvent.setup();
		renderModelForm(<CostEstimateFromLivePriceBook />, mockGPT5.id);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));
		expect(await screen.findByLabelText(/^input$/i)).toHaveValue("1.25");

		await user.clear(screen.getByLabelText(/model identifier/i));
		await screen.findByLabelText("Input price loading");
		expect(screen.queryByDisplayValue("1.25")).toBeNull();
	});

	it("shows catalog prices immediately without loading skeletons when unentitled", async () => {
		aibridgeEntitled = false;
		const getPrices = vi.spyOn(API.experimental, "getAIModelPrices");
		const user = userEvent.setup();
		renderModelForm(<CostEstimateCatalogOnlyWhenNotEntitled />, mockClaude.id);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));
		const modelInput = screen.getByLabelText(/model identifier/i);
		await user.clear(modelInput);
		await user.type(modelInput, "claude-haiku-4-5");

		expect(screen.getByLabelText(/^input$/i)).toHaveValue("1");
		expect(screen.queryByLabelText(/price loading/i)).toBeNull();
		expect(getPrices).not.toHaveBeenCalled();
	});

	it("clears a prior pricing error into loading while debounce is pending for a new model", async () => {
		vi.spyOn(API.experimental, "getAIModelPrices").mockRejectedValue(
			new Error("request failed"),
		);
		const user = userEvent.setup();
		renderModelForm(<CostEstimateError />, mockClaude.id);

		await user.click(screen.getByRole("button", { name: /cost estimate/i }));
		await screen.findByText("Couldn't load pricing.");

		await user.type(screen.getByLabelText(/model identifier/i), "-20251001");
		await screen.findByLabelText("Input price loading");
		expect(screen.queryByText("Couldn't load pricing.")).toBeNull();
	});
});
