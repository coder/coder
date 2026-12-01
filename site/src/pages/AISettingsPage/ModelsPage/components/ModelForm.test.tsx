import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { createMemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import type * as TypesGen from "#/api/typesGenerated";
import { getKnownModelsForProvider } from "#/modules/aiModels/knownModels/catalog";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { OrganizationModelsContext } from "../organizationModels";
import {
	MockAnthropicProviderState,
	MockOpenAIProviderState,
	mockGPT5,
} from "../testFixtures";
import { ModelForm } from "./ModelForm";

const renderModelForm = (
	path: string,
	props: ComponentProps<typeof ModelForm>,
) =>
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
							<ModelForm {...props} />
						</OrganizationModelsContext.Provider>
					),
				},
			],
			{ initialEntries: [path] },
		),
	);

describe("ModelForm", () => {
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
		renderModelForm("/ai/settings/models/add", {
			providerStates: [MockAnthropicProviderState],
			selectedProviderState: MockAnthropicProviderState,
			onProviderChange: vi.fn(),
			isSaving: false,
			isDeleting: false,
			onCreateModel,
			onUpdateModel: vi.fn(async () => undefined),
		});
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
		const onUpdateModel = vi.fn(
			async (
				_modelId: string,
				_req: TypesGen.UpdateChatModelRequest,
			): Promise<unknown> => undefined,
		);
		renderModelForm(`/ai/settings/models/${mockGPT5.id}`, {
			editingModel: mockGPT5,
			providerStates: [MockOpenAIProviderState, MockAnthropicProviderState],
			selectedProviderState: MockOpenAIProviderState,
			onProviderChange: vi.fn(),
			isSaving: false,
			isDeleting: false,
			onCreateModel: vi.fn(async () => undefined),
			onUpdateModel,
		});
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
});
