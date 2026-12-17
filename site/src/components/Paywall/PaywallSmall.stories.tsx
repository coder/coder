import type { Meta, StoryObj } from "@storybook/react-vite";
import { PaywallSmall } from "./PaywallSmall";

const meta: Meta<typeof PaywallSmall> = {
	title: "components/Paywall/Small",
	component: PaywallSmall,
	args: {
		message: "Workspace Proxies",
		description:
			"Workspace proxies provide low-latency connections for geo-distributed teams.",
		canViewPremium: false,
	},
};

export default meta;
type Story = StoryObj<typeof PaywallSmall>;

export const CanViewLicenses: Story = {
	args: { canViewPremium: true },
};

export const CannotViewLicenses: Story = {
	args: { canViewPremium: false },
};

export const Compact: Story = {
	args: { canViewPremium: true, compact: true },
};
