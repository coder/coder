import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { mockApiError } from "#/testHelpers/entities";
import { SaveFoundationVersionDialog } from "./SaveFoundationVersionDialog";

const meta: Meta<typeof SaveFoundationVersionDialog> = {
	title: "pages/FoundationPage/SaveFoundationVersionDialog",
	component: SaveFoundationVersionDialog,
	args: {
		open: true,
		isSaving: false,
		onClose: fn(),
		onSave: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof SaveFoundationVersionDialog>;

export const Default: Story = {};

export const Saving: Story = {
	args: { isSaving: true },
};

export const Refused: Story = {
	args: {
		error: mockApiError({
			message: "The version declares variables.",
			detail:
				"A version of a foundation cannot declare variables. It declares: region.",
			validations: [
				{ field: "file_id", detail: "Must not declare variables." },
			],
		}),
	},
};
