import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import type { BannerConfig } from "#/api/typesGenerated";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
} from "#/testHelpers/entities";
import { AnnouncementBanners } from "./AnnouncementBanners";

const mockBanners: BannerConfig[] = [
	{
		enabled: true,
		message:
			"Scheduled maintenance **Saturday 02:00 to 04:00 UTC**. [Status page](/health)",
		background_color: "#facc15",
	},
	{
		enabled: false,
		message: "This disabled banner is skipped.",
		background_color: "#000000",
	},
	{
		enabled: true,
		message:
			"A new model is available for all agents. [Read the announcement](https://changelog.example.com)",
		background_color: "#004852",
	},
	{
		enabled: true,
		message: "This deployment is classified **INTERNAL**.",
		background_color: "#abb8c3",
	},
];

const meta: Meta<typeof AnnouncementBanners> = {
	title: "modules/dashboard/AnnouncementBanners",
	component: AnnouncementBanners,
	parameters: { banners: mockBanners },
	decorators: [
		(Story, { parameters }) => (
			<DashboardContext.Provider
				value={{
					entitlements: {
						...MockEntitlements,
						features: {
							...MockEntitlements.features,
							appearance: { enabled: true, entitlement: "entitled" },
						},
					},
					experiments: [],
					appearance: {
						...MockAppearanceConfig,
						announcement_banners: parameters.banners,
					},
					buildInfo: MockBuildInfo,
					organizations: [MockDefaultOrganization],
					showOrganizations: false,
					canViewOrganizationSettings: false,
				}}
			>
				<Story />
			</DashboardContext.Provider>
		),
	],
};

export default meta;
type Story = StoryObj<typeof AnnouncementBanners>;

export const Multiple: Story = {};

export const AfterNext: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "Next announcement",
			}),
		);
	},
};

export const PreviousWrapsToLast: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "Previous announcement",
			}),
		);
	},
};

export const Single: Story = {
	parameters: { banners: [mockBanners[0]] },
};
