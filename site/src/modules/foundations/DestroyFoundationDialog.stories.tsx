import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, spyOn, userEvent } from "storybook/test";
import { API } from "#/api/api";
import { foundationImpactKey } from "#/api/queries/foundations";
import type { Foundation } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationDestroyImpact,
	mockApiError,
} from "#/testHelpers/entities";
import { DestroyFoundationDialog } from "./DestroyFoundationDialog";

const mockUnprotectedFoundation: Foundation = {
	...MockFoundation,
	prevent_destroy_with_workspaces: false,
};

const meta: Meta<typeof DestroyFoundationDialog> = {
	title: "modules/foundations/DestroyFoundationDialog",
	component: DestroyFoundationDialog,
	args: {
		foundation: MockFoundation,
		organizationName: MockDefaultOrganization.name,
		open: true,
		onClose: () => {},
	},
};

export default meta;
type Story = StoryObj<typeof DestroyFoundationDialog>;

export const Blocked: Story = {
	parameters: {
		queries: [
			{
				key: foundationImpactKey(MockFoundation.id, "destroy"),
				data: { ...MockFoundationDestroyImpact, destroy_blocked: true },
			},
		],
	},
};

export const Allowed: Story = {
	args: {
		foundation: mockUnprotectedFoundation,
	},
	parameters: {
		queries: [
			{
				key: foundationImpactKey(MockFoundation.id, "destroy"),
				data: MockFoundationDestroyImpact,
			},
		],
	},
};

export const Confirmed: Story = {
	args: {
		foundation: mockUnprotectedFoundation,
	},
	parameters: {
		queries: [
			{
				key: foundationImpactKey(MockFoundation.id, "destroy"),
				data: MockFoundationDestroyImpact,
			},
		],
	},
	// Types the name so the screenshot shows the enabled Destroy button.
	play: async () => {
		await userEvent.type(
			await screen.findByLabelText("Name of the foundation to destroy"),
			MockFoundation.name,
		);
	},
};

export const NoDependentWorkspaces: Story = {
	parameters: {
		queries: [
			{
				key: foundationImpactKey(MockFoundation.id, "destroy"),
				data: { ...MockFoundationDestroyImpact, templates: [] },
			},
		],
	},
};

export const LoadingImpact: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationImpact").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const ImpactError: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationImpact").mockRejectedValue(
			mockApiError({ message: "Internal error assessing foundation impact." }),
		);
	},
};

export const Conflict: Story = {
	args: {
		foundation: mockUnprotectedFoundation,
	},
	parameters: {
		queries: [
			{
				key: foundationImpactKey(MockFoundation.id, "destroy"),
				data: MockFoundationDestroyImpact,
			},
		],
	},
	beforeEach: () => {
		// The conflict refetches the impact.
		spyOn(API.experimental, "getFoundationImpact").mockResolvedValue(
			MockFoundationDestroyImpact,
		);
		spyOn(API.experimental, "createFoundationBuild").mockRejectedValue({
			...mockApiError({
				message:
					"Another Apply or Destroy is in progress: foundation build test-foundation-running-apply-build.",
				detail: "Wait for it to finish or cancel it.",
			}),
			status: 409,
		});
	},
	// Submits the Destroy so the screenshot shows how a conflict is explained.
	play: async () => {
		await userEvent.type(
			await screen.findByLabelText("Name of the foundation to destroy"),
			MockFoundation.name,
		);
		await userEvent.click(screen.getByRole("button", { name: "Destroy" }));
	},
};

export const BlockedAfterOpening: Story = {
	args: {
		foundation: {
			...mockUnprotectedFoundation,
			status: "needs_reconciliation",
		},
	},
	parameters: {
		queries: [
			{
				key: foundationImpactKey(MockFoundation.id, "destroy"),
				data: MockFoundationDestroyImpact,
			},
		],
	},
};
