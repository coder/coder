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

export const NoLicense: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(canvas.getByLabelText(/^Business email/)).toBeVisible();
		// The button stays enabled and surfaces validation errors on submit.
		await expect(
			canvas.getByRole("button", { name: "Start a trial" }),
		).toBeEnabled();
	},
};

export const NoLicenseWithoutPermission: Story = {
	args: {
		canRequestTrial: false,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(
			canvas.getByText("Contact your deployment administrator for Premium."),
		).toBeVisible();
	},
};

export const TrialActive: Story = {
	args: {
		hasLicense: true,
		isTrial: true,
		trialDaysRemaining: 23,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(
			canvas.getByRole("heading", {
				name: "23 days remaining",
				level: 1,
			}),
		).toBeVisible();
		await expect(
			canvas.getByRole("link", { name: /contact sales/i }),
		).toHaveAttribute("href", "https://coder.com/contact/sales");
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
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(
			canvas.getByRole("link", { name: /contact sales/i }),
		).toBeVisible();
	},
};

export const TrialExpired: Story = {
	args: {
		hasLicense: true,
		isTrial: true,
		trialDaysRemaining: -3,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(
			canvas.getByRole("link", { name: /contact sales/i }),
		).toBeVisible();
	},
};

export const LicenseActive: Story = {
	args: {
		hasLicense: true,
		isTrial: false,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		// Copy stays license-neutral: this state also covers Enterprise licenses.
		await expect(
			canvas.getByRole("heading", {
				name: "A license is already installed",
				level: 1,
			}),
		).toBeVisible();
		await expect(
			canvas.getByRole("link", { name: "View licenses" }),
		).toHaveAttribute("href", "/deployment/licenses");
	},
};
