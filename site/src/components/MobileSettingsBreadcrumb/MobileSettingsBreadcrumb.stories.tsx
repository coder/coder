import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { MobileSettingsBreadcrumb } from "./MobileSettingsBreadcrumb";

const meta: Meta<typeof MobileSettingsBreadcrumb> = {
	title: "components/MobileSettingsBreadcrumb",
	component: MobileSettingsBreadcrumb,
	args: {
		items: [
			{
				label: "Deployment",
				menu: [{ label: "Deployment", to: "/deployment" }],
			},
			{
				label: "User authentication",
				current: true,
				menu: [
					{ label: "Overview", to: "/deployment/overview" },
					{ label: "Licenses", to: "/deployment/licenses" },
					{ label: "Appearance", to: "/deployment/appearance" },
					{
						label: "User authentication",
						to: "/deployment/userauth",
						current: true,
					},
					{
						label: "External authentication",
						to: "/deployment/external-auth",
					},
					{
						label: "OAuth2 applications",
						to: "/deployment/oauth2-provider/apps",
					},
					{ label: "Network", to: "/deployment/network" },
					{
						label: "Workspace proxies",
						to: "/deployment/workspace-proxies",
					},
					{ label: "Security", to: "/deployment/security" },
					{ label: "Observability", to: "/deployment/observability" },
					{ label: "Users", to: "/deployment/users" },
					{ label: "Groups", to: "/deployment/groups" },
					{
						label: "IdP organization sync",
						to: "/deployment/idp-org-sync",
					},
					{
						label: "Notifications",
						to: "/deployment/notifications",
					},
				],
			},
		],
	},
};

export default meta;
type Story = StoryObj<typeof MobileSettingsBreadcrumb>;

export const OpenAt320Pixels: Story = {
	parameters: {
		viewport: {
			defaultViewport: "narrow320",
			options: {
				narrow320: {
					name: "320 pixels wide",
					styles: { width: "320px", height: "568px" },
					type: "mobile",
				},
			},
		},
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "User authentication",
			}),
		);
	},
};

export const AISettingsAdminSwitcherOnPhone: Story = {
	args: {
		items: [
			{
				label: "AI settings",
				menu: [
					{ label: "Deployment", to: "/deployment" },
					{ label: "Organizations", to: "/organizations" },
					{ label: "AI", to: "/ai/settings", current: true },
				],
			},
			{
				label: "Templates",
				current: true,
				menu: [
					{
						label: "Templates",
						to: "/ai/settings/templates",
						current: true,
					},
					{ label: "Models", to: "/ai/settings/models" },
				],
			},
		],
	},
	parameters: {
		pixel: { matrix: { viewports: ["phone"] } },
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "AI settings" }),
		);
	},
};

export const AISettingsOnlyAdminAreaOnPhone: Story = {
	args: {
		items: [
			{ label: "AI settings" },
			{
				label: "Templates",
				current: true,
				menu: [
					{
						label: "Templates",
						to: "/ai/settings/templates",
						current: true,
					},
					{ label: "Models", to: "/ai/settings/models" },
				],
			},
		],
	},
	parameters: {
		pixel: { matrix: { viewports: ["phone"] } },
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Templates" }),
		);
	},
};
