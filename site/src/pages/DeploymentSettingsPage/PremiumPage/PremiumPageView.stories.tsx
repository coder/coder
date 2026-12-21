import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, within } from "storybook/test";
import { PremiumPageView } from "./PremiumPageView";

const meta: Meta<typeof PremiumPageView> = {
	title: "pages/DeploymentSettingsPage/PremiumPageView",
	component: PremiumPageView,
	args: {
		hasLicense: false,
		isTrial: false,
		canRequestTrial: true,
		trialDaysRemaining: undefined,
		isSubmitting: false,
		onSubmit: fn(),
	},
};

export default meta;

type Story = StoryObj<typeof PremiumPageView>;

export const NoLicense: Story = {};

export const NoLicenseWithoutPermission: Story = {
	args: {
		canRequestTrial: false,
	},
};

export const TrialActive: Story = {
	args: {
		hasLicense: true,
		isTrial: true,
		trialDaysRemaining: 23,
	},
};

export const TrialActiveSingleDay: Story = {
	args: {
		hasLicense: true,
		isTrial: true,
		trialDaysRemaining: 1,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(canvas.getByText("1 day remaining")).toBeVisible();
	},
};

export const TrialExpiryUnavailable: Story = {
	args: {
		hasLicense: true,
		isTrial: true,
		trialDaysRemaining: undefined,
	},
};

export const TrialExpired: Story = {
	args: {
		hasLicense: true,
		isTrial: true,
		trialDaysRemaining: -3,
	},
};

export const LicenseActive: Story = {
	args: {
		hasLicense: true,
		isTrial: false,
	},
};
