import type { Meta, StoryObj } from "@storybook/react-vite";
import { PaywallPremium } from "./PaywallPremium";

const meta: Meta<typeof PaywallPremium> = {
	title: "components/Paywall/Premium",
	component: PaywallPremium,
	args: {
		description: "You need a Premium license to use this feature.",
		canViewPremium: false,
	},
};

export default meta;
type Story = StoryObj<typeof PaywallPremium>;

export const CanViewLicenses: Story = {
	args: { canViewPremium: true },
};

export const CannotViewLicenses: Story = {
	args: { canViewPremium: false },
};

export const Light: Story = {
	args: { canViewPremium: true },
	parameters: { themes: { themeOverride: "light" } },
};
