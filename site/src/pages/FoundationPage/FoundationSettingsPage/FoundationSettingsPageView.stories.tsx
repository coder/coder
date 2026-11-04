import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import {
	MockFoundation,
	MockFoundationDeleteBuild,
	MockFoundationRunningApplyBuild,
	mockApiError,
} from "#/testHelpers/entities";
import { FoundationSettingsPageView } from "./FoundationSettingsPageView";

const meta: Meta<typeof FoundationSettingsPageView> = {
	title: "pages/FoundationPage/FoundationSettingsPageView",
	component: FoundationSettingsPageView,
	args: {
		foundation: MockFoundation,
		canUpdate: true,
		canApply: true,
		canDelete: true,
		isUpdating: false,
		updateError: undefined,
		onUpdate: fn(),
		deletionBuild: undefined,
		isDeleting: false,
		onDelete: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationSettingsPageView>;

export const WithApplyPermission: Story = {};

export const WithoutApplyPermission: Story = {
	args: { canApply: false },
	// Focuses the locked switch so the screenshot shows why it is locked.
	play: ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("switch", { name: /prevent destroy/i })
			.focus();
	},
};

export const DeleteOnly: Story = {
	args: { canUpdate: false, canApply: false },
};

export const Saving: Story = {
	args: { isUpdating: true },
};

export const SaveError: Story = {
	args: {
		updateError: mockApiError({
			message:
				"Changing destroy protection requires permission to apply the foundation.",
			detail:
				"Destroy protection guards workspaces that depend on the foundation, so changing it takes the same permission as Destroy.",
		}),
	},
};

export const ActiveBuild: Story = {
	args: {
		foundation: {
			...MockFoundation,
			active_build_id: MockFoundationRunningApplyBuild.id,
		},
	},
};

export const DeletionQueued: Story = {
	args: {
		foundation: {
			...MockFoundation,
			active_build_id: MockFoundationDeleteBuild.id,
		},
		deletionBuild: MockFoundationDeleteBuild,
	},
};

export const DeleteDialogOpen: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("button", { name: "Delete foundation" }),
		);
	},
};
