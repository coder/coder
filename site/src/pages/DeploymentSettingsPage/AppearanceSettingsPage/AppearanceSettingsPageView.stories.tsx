import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, waitFor, within } from "storybook/test";
import { MockPermissions } from "#/testHelpers/entities";
import { AppearanceSettingsPageView } from "./AppearanceSettingsPageView";

const meta: Meta<typeof AppearanceSettingsPageView> = {
	title: "pages/DeploymentSettingsPage/AppearanceSettingsPageView",
	component: AppearanceSettingsPageView,
	args: {
		appearance: {
			application_name: "Foobar",
			logo_url: "https://github.com/coder.png",
			square_logo_url: "",
			service_banner: {
				enabled: false,
				message: "",
				background_color: "#00ff00",
			},
			announcement_banners: [
				{
					enabled: true,
					message: "The beep-bop will be boop-beeped on Saturday at 12AM PST.",
					background_color: "#ffaff3",
				},
			],
			codernauts_enabled: true,
		},
		isEntitled: false,
		canViewPremium: MockPermissions.viewAllLicenses,
		onSaveAppearance: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof AppearanceSettingsPageView>;

export const Entitled: Story = {
	args: {
		isEntitled: true,
	},
};

export const NotEntitled: Story = {};

export const NotEntitledWithoutLicenseAccess: Story = {
	args: {
		canViewPremium: false,
	},
};

export const CodernautsToggle: Story = {
	args: {
		isEntitled: true,
	},
	play: async ({ canvasElement, args, step }) => {
		const canvas = within(canvasElement);
		await step("switching off saves the game as disabled", async () => {
			const switchEl = canvas.getByRole("switch", {
				name: "Codernauts game",
			});
			expect(switchEl).toBeChecked();
			await userEvent.click(switchEl);
			await waitFor(() =>
				expect(args.onSaveAppearance).toHaveBeenCalledWith({
					codernauts_enabled: false,
				}),
			);
		});
	},
};

export const CodernautsToggleNotEntitled: Story = {
	play: async ({ canvasElement, args, step }) => {
		const canvas = within(canvasElement);
		await step("the switch saves even without entitlement", async () => {
			const switchEl = canvas.getByRole("switch", {
				name: "Codernauts game",
			});
			expect(switchEl).toBeEnabled();
			await userEvent.click(switchEl);
			await waitFor(() =>
				expect(args.onSaveAppearance).toHaveBeenCalledWith({
					codernauts_enabled: false,
				}),
			);
		});
	},
};
