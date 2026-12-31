import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import CreateTokenPage from "./CreateTokenPage";
import { NANO_DAY } from "./utils";

const meta: Meta<typeof CreateTokenPage> = {
	title: "components/CreateTokenPage",
	component: CreateTokenPage,
	parameters: {
		queries: [
			{
				key: ["tokenconfig"],
				data: { max_token_lifetime: 1_000 },
			},
		],
	},
};

export default meta;
type Story = StoryObj<typeof CreateTokenPage>;

export const Default: Story = {
	args: {
		now: new Date("2026-03-12T12:00:00Z"),
	},
};

export const Loading: Story = {
	beforeEach: () => {
		spyOn(API, "getTokenConfig").mockImplementation(
			() => new Promise(() => undefined),
		);
	},
	parameters: { queries: [] },
};

export const ConfigError: Story = {
	beforeEach: () => {
		spyOn(API, "getTokenConfig").mockRejectedValue(
			new Error("Failed to load token configuration"),
		);
	},
	parameters: { queries: [] },
	play: async ({ canvasElement }) => {
		await within(canvasElement).findByText(
			"Failed to load token configuration",
		);
	},
};

export const CustomLifetime: Story = {
	beforeEach: () => {
		spyOn(API, "getTokenConfig").mockResolvedValue({
			max_token_lifetime: 90 * NANO_DAY,
		});
	},
	parameters: { queries: [] },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("combobox", { name: /Lifetime/ }),
		);
		await userEvent.click(screen.getByRole("option", { name: "Custom" }));
	},
};
