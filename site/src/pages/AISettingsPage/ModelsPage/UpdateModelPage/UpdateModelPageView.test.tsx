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
} from "../testFixtures";
import UpdateModelPageView from "./UpdateModelPageView";

type LoadedProps = Extract<
	React.ComponentProps<typeof UpdateModelPageView>,
	{ state: "loaded" }
>;

const renderUpdateModelPageView = (overrides: Partial<LoadedProps> = {}) => {
	const onUpdateModel = vi.fn(
		async (
			_modelId: string,
			_req: TypesGen.UpdateChatModelRequest,
		): Promise<unknown> => undefined,
	);
	const onDeleteModel = vi.fn(async (_modelId: string) => undefined);
	const onDuplicate = vi.fn();
	const onToggleEnabled = vi.fn();
	const path = `/ai/settings/models/${mockGPT5.id}`;

	const props: LoadedProps = {
		state: "loaded",
		model: mockGPT5,
		providerStates: [MockOpenAIProviderState, MockAnthropicProviderState],
		selectedProviderState: MockOpenAIProviderState,
		onProviderChange: vi.fn(),
		isSaving: false,
		isDeleting: false,
		canCreateModel: true,
		canUpdateModel: true,
		canDeleteModel: true,
		canShareModel: false,
		onUpdateModel,
		onDeleteModel,
		onDuplicate,
		onToggleEnabled,
		...overrides,
	};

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
							<UpdateModelPageView {...props} />
						</OrganizationModelsContext.Provider>
					),
				},
			],
			{ initialEntries: [path] },
		),
	);

	return { onUpdateModel, onDeleteModel, onDuplicate, onToggleEnabled };
};

describe("UpdateModelPageView", () => {
	it("disables editing and invokes onDuplicate for a create-only user", async () => {
		const user = userEvent.setup();
		const { onDuplicate } = renderUpdateModelPageView({
			canCreateModel: true,
			canUpdateModel: false,
			canDeleteModel: false,
		});

		expect(screen.getByLabelText(/model identifier/i)).toBeDisabled();
		expect(
			screen.queryByRole("button", { name: /^update model$/i }),
		).toBeNull();
		expect(screen.queryByRole("switch", { name: /model enabled/i })).toBeNull();

		await user.click(screen.getByRole("button", { name: /model actions/i }));
		const menu = await screen.findByRole("menu");
		expect(
			within(menu).queryByRole("menuitem", { name: /delete/i }),
		).toBeNull();
		await user.click(
			within(menu).getByRole("menuitem", { name: /duplicate model/i }),
		);

		expect(onDuplicate).toHaveBeenCalledTimes(1);
	});

	it("toggles enabled state and submits updates for an update-only user", async () => {
		const user = userEvent.setup();
		const { onToggleEnabled, onUpdateModel } = renderUpdateModelPageView({
			model: { ...mockGPT5, is_default: false },
			canCreateModel: false,
			canUpdateModel: true,
			canDeleteModel: false,
		});

		expect(screen.getByLabelText(/model identifier/i)).toBeEnabled();
		expect(screen.queryByRole("button", { name: /model actions/i })).toBeNull();

		await user.click(screen.getByRole("switch", { name: /model enabled/i }));
		expect(onToggleEnabled).toHaveBeenCalledTimes(1);
		expect(onToggleEnabled).toHaveBeenCalledWith(false);

		const displayName = screen.getByLabelText(/display name/i);
		await user.clear(displayName);
		await user.type(displayName, "Updated model");
		await user.click(screen.getByRole("button", { name: /^update model$/i }));

		await waitFor(() =>
			expect(onUpdateModel).toHaveBeenCalledWith(
				mockGPT5.id,
				expect.objectContaining({ display_name: "Updated model" }),
			),
		);
	});
});
