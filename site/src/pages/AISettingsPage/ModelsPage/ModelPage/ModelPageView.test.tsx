import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import type { AIModel } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { OrganizationModelsContext } from "../organizationModels";
import { mockAIModel, mockGPT5 } from "../testFixtures";
import type { ModelPriceEditing } from "./components/ModelPricingSection";
import type { ConfigurationEditing } from "./configurationRequests";
import ModelPageView from "./ModelPageView";

const mockPriceEditing: ModelPriceEditing = {
	onSave: vi.fn(),
	onRemove: vi.fn(),
	isSaving: false,
	isRemoving: false,
	error: undefined,
};

const mockConfigurationEditing: ConfigurationEditing = {
	canCreate: true,
	canUpdate: true,
	canDelete: true,
	canShare: false,
	organizationDefault: mockGPT5,
	organizationDefaultLoaded: true,
	onCreate: vi.fn().mockResolvedValue(undefined),
	onUpdate: vi.fn().mockResolvedValue(undefined),
	onDelete: vi.fn().mockResolvedValue(undefined),
};

const modelPath = `/ai/settings/models/governance/${mockAIModel.id}`;

const renderView = (model: AIModel = mockAIModel) =>
	renderWithRouter(
		createMemoryRouter(
			[
				{
					path: "/ai/settings/models/governance/:aiModelId",
					element: (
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
							<ModelPageView
								state="loaded"
								model={model}
								organizationName={MockDefaultOrganization.name}
								priceEditing={mockPriceEditing}
								configurationEditing={mockConfigurationEditing}
							/>
						</OrganizationModelsContext.Provider>
					),
				},
				{ path: "/ai/settings/models", element: <div>Models</div> },
				{
					path: "/ai/settings/models/:modelId",
					element: <div>Configuration editor</div>,
				},
			],
			{ initialEntries: [`${modelPath}?search=gpt`] },
		),
	);

describe("ModelPageView", () => {
	it("goes back to the organization's models and keeps the list's filters", async () => {
		const user = userEvent.setup();
		const { router } = renderView();

		await user.click(
			await screen.findByRole("link", { name: "Back to models" }),
		);

		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/ai/settings/models");
		});
		const params = new URLSearchParams(router.state.location.search);
		expect(params.get("org")).toBe(MockDefaultOrganization.name);
		expect(params.get("search")).toBe("gpt");
	});

	it("links a deleted provider's configurations to their editor, which can reconnect them", async () => {
		const user = userEvent.setup();
		const { router } = renderView({
			...mockAIModel,
			provider: { ...mockAIModel.provider, deleted: true },
		});

		await user.click(await screen.findByRole("link", { name: "GPT-5" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/ai/settings/models/${mockGPT5.id}`,
			),
		);
		const params = new URLSearchParams(router.state.location.search);
		expect(params.get("org")).toBe(MockDefaultOrganization.name);
		expect(params.get("search")).toBe("gpt");
	});

	it.each([
		{
			name: "an edited price",
			edit: async (user: ReturnType<typeof userEvent.setup>) => {
				await user.type(await screen.findByLabelText("Cache write"), "1");
			},
		},
		{
			name: "an edited configuration",
			edit: async (user: ReturnType<typeof userEvent.setup>) => {
				await user.click(await screen.findByRole("button", { name: "GPT-5" }));
				await user.type(screen.getByLabelText("Display name"), " edited");
			},
		},
		{
			name: "a new configuration",
			edit: async (user: ReturnType<typeof userEvent.setup>) => {
				await user.click(
					await screen.findByRole("button", { name: "Add configuration" }),
				);
			},
		},
	])("asks before leaving with $name", async ({ edit }) => {
		const user = userEvent.setup();
		const { router } = renderView();

		await edit(user);
		await user.click(screen.getByRole("link", { name: "Back to models" }));
		expect(router.state.location.pathname).toBe(modelPath);

		await user.click(await screen.findByRole("button", { name: "Leave" }));
		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/ai/settings/models"),
		);
	});

	it.each([
		{
			name: "a cancelled price edit",
			editAndCancel: async (user: ReturnType<typeof userEvent.setup>) => {
				await user.type(await screen.findByLabelText("Cache write"), "1");
				await user.click(await screen.findByRole("button", { name: "Cancel" }));
			},
		},
		{
			name: "retyping the same price",
			editAndCancel: async (user: ReturnType<typeof userEvent.setup>) => {
				const input = await screen.findByLabelText("Input");
				await user.clear(input);
				await user.type(input, "1.00");
			},
		},
		{
			name: "a removed new configuration",
			editAndCancel: async (user: ReturnType<typeof userEvent.setup>) => {
				await user.click(
					await screen.findByRole("button", { name: "Add configuration" }),
				);
				await user.click(await screen.findByRole("button", { name: "Cancel" }));
			},
		},
	])("leaves without asking after $name", async ({ editAndCancel }) => {
		const user = userEvent.setup();
		const { router } = renderView();

		await editAndCancel(user);
		await user.click(screen.getByRole("link", { name: "Back to models" }));

		expect(router.state.location.pathname).toBe("/ai/settings/models");
	});
});
