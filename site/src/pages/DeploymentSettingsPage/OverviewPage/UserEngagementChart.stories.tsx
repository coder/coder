import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { UserEngagementChart } from "./UserEngagementChart";

const meta: Meta<typeof UserEngagementChart> = {
	title: "pages/DeploymentSettingsPage/GeneralSettingsPage/UserEngagementChart",
	component: UserEngagementChart,
	args: {
		data: [
			{ date: "1/1/2024", users: 140 },
			{ date: "1/2/2024", users: 175 },
			{ date: "1/3/2024", users: 120 },
			{ date: "1/4/2024", users: 195 },
			{ date: "1/5/2024", users: 230 },
			{ date: "1/6/2024", users: 130 },
			{ date: "1/7/2024", users: 210 },
		],
	},
};

export default meta;
type Story = StoryObj<typeof UserEngagementChart>;

export const Loaded: Story = {};

// Large counts are abbreviated (250K, 1M) so the y-axis stays narrow on phones.
export const LargeValues: Story = {
	parameters: {
		pixel: { matrix: { viewports: ["phone", "desktop"] } },
	},
	args: {
		data: [
			{ date: "1/1/2024", users: 400000 },
			{ date: "1/2/2024", users: 1000000 },
			{ date: "1/3/2024", users: 600000 },
		],
	},
};

export const KeyboardHighlight: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const chart = await canvas.findByRole("group", {
			name: /^User engagement chart\./,
		});
		chart.focus();
		await userEvent.keyboard("{ArrowRight}");
		await canvas.findByRole("img", { name: /^175 users, / });
	},
};

export const DataTableOpen: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Data table" }),
		);
	},
};

export const Empty: Story = {
	args: {
		data: [],
	},
};

export const Loading: Story = {
	args: {
		data: undefined,
	},
};
