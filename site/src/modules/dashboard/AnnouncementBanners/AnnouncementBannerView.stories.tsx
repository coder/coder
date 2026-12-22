import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { AnnouncementBannerView } from "./AnnouncementBannerView";

const meta: Meta<typeof AnnouncementBannerView> = {
	title: "modules/dashboard/AnnouncementBannerView",
	component: AnnouncementBannerView,
};

export default meta;
type Story = StoryObj<typeof AnnouncementBannerView>;

export const Production: Story = {
	args: {
		message: "Unfortunately, there's a radio connected to my brain.",
		backgroundColor: "#ffaff3",
	},
};

export const Preview: Story = {
	args: {
		message: "バアン バン バン バン バアン ブレイバアン！",
		backgroundColor: "#4cd473",
	},
};

export const WithLink: Story = {
	args: {
		message:
			"Scheduled maintenance **Saturday 02:00 to 04:00 UTC**. [Status page](https://status.coder.com)",
		backgroundColor: "#004852",
	},
};

export const WithPagination: Story = {
	args: {
		message:
			"Scheduled maintenance **Saturday 02:00 to 04:00 UTC**. [Status page](https://status.coder.com)",
		backgroundColor: "#facc15",
		pagination: {
			index: 0,
			total: 3,
			onPrevious: fn(),
			onNext: fn(),
		},
	},
};
