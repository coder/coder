import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import type * as TypesGen from "#/api/typesGenerated";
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
	mockGPT5WithAcceptedEfforts,
	mockGPT5WithSelectableEfforts,
} from "../testFixtures";
import { ModelForm } from "./ModelForm";

const renderForm = (
	modelProps: Pick<
		React.ComponentProps<typeof ModelForm>,
		"editingModel" | "duplicateSourceModel"
	>,
) => {
	const onUpdateModel = vi.fn(
		async (
			_modelId: string,
			_req: TypesGen.UpdateChatModelRequest,
		): Promise<unknown> => undefined,
	);
	const path = "/ai/settings/models/form";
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
								{...modelProps}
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
		const onUpdateModel = renderForm({ editingModel: mockGPT5 });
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
		const onUpdateModel = renderForm({ editingModel: mockGPT5 });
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

	it("keeps the stored accepted reasoning efforts that the admin does not remove", async () => {
		const onUpdateModel = renderForm({
			editingModel: mockGPT5WithAcceptedEfforts,
		});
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
		const onUpdateModel = renderForm({
			editingModel: mockGPT5WithAcceptedEfforts,
		});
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

	it("saves no accepted reasoning efforts once the admin clears them", async () => {
		const onUpdateModel = renderForm({
			editingModel: mockGPT5WithAcceptedEfforts,
		});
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

	it.each([
		{
			name: "the levels users can select for the saved model",
			modelProps: { editingModel: mockGPT5WithSelectableEfforts },
			description:
				"Reasoning efforts users can select with the saved settings: None, Minimal, Low, Medium, High.",
		},
		{
			name: "that users can't select a level for the saved model",
			modelProps: { editingModel: mockGPT5 },
			description:
				"With the saved settings, users can't select a reasoning effort.",
		},
		{
			name: "nothing for a copy that is not saved yet",
			modelProps: { duplicateSourceModel: mockGPT5WithSelectableEfforts },
			description: "",
		},
		{
			name: "nothing for a new model",
			modelProps: {},
			description: "",
		},
	])(
		"describes the accepted reasoning efforts field with $name",
		async ({ modelProps, description }) => {
			renderForm(modelProps);
			const user = userEvent.setup();

			await user.click(screen.getByRole("button", { name: /advanced/i }));

			expect(
				screen.getByRole("combobox", { name: /accepted reasoning efforts/i }),
			).toHaveAccessibleDescription(description);
		},
	);
});
