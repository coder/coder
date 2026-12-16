import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen } from "storybook/test";
import { withToaster } from "#/testHelpers/storybook";
import { UpdateCheckNotice } from "./UpdateCheckNotice";

const meta: Meta<typeof UpdateCheckNotice> = {
	title: "modules/dashboard/UpdateCheckNotice",
	component: UpdateCheckNotice,
	decorators: [withToaster],
	args: {
		version: "v0.12.9",
		releaseNotesUrl: "https://github.com/coder/coder/releases/tag/v0.12.9",
		onDismiss: fn(),
	},
	parameters: {
		layout: "fullscreen",
	},
	// The toast renders in a portal; wait for it so the screenshot captures it.
	play: async () => {
		await screen.findByText(/Coder v0\.12\.9 is now available/);
	},
};

export default meta;
type Story = StoryObj<typeof UpdateCheckNotice>;

export const Default: Story = {};
