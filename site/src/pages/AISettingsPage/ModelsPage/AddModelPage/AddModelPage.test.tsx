import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API, withDefaultFeatures } from "#/api/api";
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
import { OrganizationModelsContext } from "../organizationModels";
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

const addModel = async (
	permissions: OrganizationPermissions,
	{ setAsDefault = false } = {},
) => {
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [],
		providers: [MockChatModelProviderDescriptor],
		unsupported_providers: [],
	});
	vi.spyOn(API.experimental, "getAIModelPrices").mockResolvedValue([]);
	const path = "/ai/settings/models/add";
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
								permissions,
								requestedOrganizationDenied: false,
							}}
						>
							<AddModelPage />
						</OrganizationModelsContext.Provider>
					),
				},
				{ path: "/ai/settings/models/:modelId", element: null },
			],
			{ initialEntries: [path] },
		),
	);
	const knownModel = getKnownModelsForProvider("openai")[0];
	const user = userEvent.setup();
	await user.click(
		await screen.findByRole("combobox", { name: /model identifier/i }),
	);
	await user.keyboard(knownModel.modelIdentifier);
	await user.click(
		await screen.findByRole("option", {
			name: (name) => name.includes(knownModel.modelIdentifier),
		}),
	);
	if (setAsDefault) {
		await user.click(
			screen.getByRole("checkbox", {
				name: /set as coder agents default model/i,
			}),
		);
	}
	await user.click(screen.getByRole("button", { name: /add model/i }));
};

describe("AddModelPage", () => {
	it("creates the AI Governance model when the user can", async () => {
		const createAIModel = vi
			.spyOn(API.experimental, "createAIModel")
			.mockResolvedValue(MockAIModel);
		const createChatModel = vi.spyOn(API.experimental, "createChatModel");

		await addModel(MockOrganizationPermissions);

		await waitFor(() => expect(createAIModel).toHaveBeenCalled());
		expect(createChatModel).not.toHaveBeenCalled();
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

			await addModel(permissions);

			await waitFor(() => expect(createChatModel).toHaveBeenCalled());
			expect(createAIModel).not.toHaveBeenCalled();
		},
	);

	it("warns instead of confirming when the default can't be set", async () => {
		vi.spyOn(API.experimental, "createAIModel").mockResolvedValue(MockAIModel);
		vi.spyOn(API.experimental, "updateChatModel").mockRejectedValue(
			new Error("default failed"),
		);
		const warning = vi.spyOn(toast, "warning");
		const success = vi.spyOn(toast, "success");

		await addModel(MockOrganizationPermissions, { setAsDefault: true });

		await waitFor(() => expect(warning).toHaveBeenCalled());
		expect(success).not.toHaveBeenCalled();
	});
});
