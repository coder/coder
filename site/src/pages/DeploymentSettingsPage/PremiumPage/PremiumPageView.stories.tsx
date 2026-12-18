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

		// The hero tracks the panel, so the trial pitch only appears here.
		await expect(
			canvas.getByRole("heading", {
				name: "Start an unlimited 30-day Coder trial",
				level: 2,
			}),
		).toBeInTheDocument();
		await expect(canvas.getByLabelText(/^Business email/)).toBeVisible();
		// The button stays enabled and surfaces validation errors on submit.
		await expect(
			canvas.getByRole("button", { name: "Start a trial" }),
		).toBeEnabled();
		// Requesting a trial replaces the old contact-sales upsell.
		await expect(
			canvas.queryByRole("link", { name: /contact sales/i }),
		).not.toBeInTheDocument();
	},
};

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
		await expect(
			canvas.queryByLabelText(/^Business email/),
		).not.toBeInTheDocument();
		// The upsell drops the secondary CTA and the feature checklist so it no
		// longer mirrors the trial request form.
		await expect(
			canvas.queryByRole("link", { name: "View licenses" }),
		).not.toBeInTheDocument();
		await expect(
			canvas.queryByText("24x7 global support with SLA"),
		).not.toBeInTheDocument();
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
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		// An elapsed trial must never render a negative count.
		await expect(canvas.queryByText(/remaining/)).not.toBeInTheDocument();
		await expect(canvas.queryByText(/-3/)).not.toBeInTheDocument();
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
		// An installed license collapses the two-column pitch into the banner.
		await expect(
			canvas.queryByRole("heading", { level: 2 }),
		).not.toBeInTheDocument();
		await expect(
			canvas.queryByLabelText(/^Business email/),
		).not.toBeInTheDocument();
	},
};
