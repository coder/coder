import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, within } from "storybook/test";
import {
	MockAIGatewayKeys,
	MockPermissions,
	mockApiError,
} from "#/testHelpers/entities";
import { docs } from "#/utils/docs";
import { GatewayKeysPageView } from "./GatewayKeysPageView";

const pixelCapture = { pixel: { exclude: false } };

const meta: Meta<typeof GatewayKeysPageView> = {
	title: "pages/AISettingsPage/GatewayKeysPageView",
	component: GatewayKeysPageView,
	// TODO: Move the remaining play assertions to Vitest before enabling Pixel capture.
	parameters: { pixel: { exclude: true } },
	args: {
		keys: MockAIGatewayKeys,
		isLoading: false,
		error: null,
		showPaywall: false,
		permissions: MockPermissions,
		onCreateKey: fn(),
		onDeleteKey: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof GatewayKeysPageView>;

export const Default: Story = {
	// Relative timestamps in the key rows make this frame depend on the clock.
	parameters: { pixel: { exclude: true } },
};

export const Loading: Story = {
	parameters: pixelCapture,
	args: {
		isLoading: true,
		keys: [],
	},
};

export const Empty: Story = {
	args: {
		keys: [],
	},
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		const [, emptyCta] = await canvas.findAllByRole("button", {
			name: /create key/i,
		});
		await userEvent.click(emptyCta);
		await expect(args.onCreateKey).toHaveBeenCalledTimes(1);
	},
};

export const LoadError: Story = {
	parameters: pixelCapture,
	args: {
		keys: [],
		error: mockApiError({ message: "Failed to load AI Gateway keys" }),
	},
};

export const Paywall: Story = {
	args: {
		showPaywall: true,
		keys: [],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		const cta = canvas.getByRole("link", { name: "Start trial for free" });
		await expect(cta).toHaveAttribute("href", "/deployment/premium");
		await expect(
			canvas.getByRole("link", { name: /View docs/ }),
		).toHaveAttribute(
			"href",
			docs("/ai-governance/connect/standalone#create-a-gateway-key"),
		);
	},
};

export const PaywallWithoutLicenseAccess: Story = {
	parameters: pixelCapture,
	args: {
		...Paywall.args,
		permissions: { ...MockPermissions, viewAllLicenses: false },
	},
};

export const ClickCreate: Story = {
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		const button = await canvas.findByRole("button", { name: /create key/i });
		await userEvent.click(button);
		await expect(args.onCreateKey).toHaveBeenCalledTimes(1);
	},
};

export const ClickDelete: Story = {
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		const button = await canvas.findByRole("button", {
			name: `Delete ${MockAIGatewayKeys[0].name}`,
		});
		await userEvent.click(button);
		await expect(args.onDeleteKey).toHaveBeenCalledWith(MockAIGatewayKeys[0]);
	},
};
