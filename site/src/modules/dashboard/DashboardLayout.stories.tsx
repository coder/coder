import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, screen, userEvent, within } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { buildInfoKey } from "#/api/queries/buildInfo";
import { HEALTH_QUERY_KEY } from "#/api/queries/debug";
import { deploymentStatsQueryKey } from "#/api/queries/deployment";
import { organizationsPermissions } from "#/api/queries/organizations";
import { updateCheckQueryKey } from "#/api/queries/updateCheck";
import type { BannerConfig, UpdateCheckResponse } from "#/api/typesGenerated";
import {
	MockBuildInfo,
	MockDefaultOrganization,
	MockDeploymentStats,
	MockHealth,
	MockNoOrganizationPermissions,
	MockNoPermissions,
	MockPermissions,
	MockUpdateCheck,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import { pixelWithPhone, pixelWithTablet } from "#/testHelpers/pixel";
import {
	mockEmptyInbox,
	withAuthProvider,
	withDashboardProvider,
	withProxyProvider,
} from "#/testHelpers/storybook";
import { DashboardFullPage, DashboardLayout } from "./DashboardLayout";

const outdatedUpdateCheck: UpdateCheckResponse = {
	...MockUpdateCheck,
	current: false,
	version: "v0.12.9",
	url: "https://github.com/coder/coder/releases/tag/v0.12.9",
};

const pageContent = (
	<DashboardFullPage className="p-6">
		<h1>Workspaces</h1>
		<p>Page content rendered in the dashboard outlet.</p>
	</DashboardFullPage>
);

const mockMobileAnnouncementBanner: BannerConfig = {
	enabled: true,
	message: "Scheduled maintenance is in progress.",
	background_color: "#1d4868",
};

const mockMobilePrereleaseBuildInfo = {
	...MockBuildInfo,
	version: "v2.33.0-rc.1+727ec00f7",
	external_url: "https://example.com/commits/727ec00f7",
};

const mobileSettingsPageContent = (
	<DashboardFullPage>
		<div className="flex min-h-full flex-col gap-3 p-4">
			<nav
				aria-label="Settings breadcrumb"
				className="flex h-12 shrink-0 items-center gap-2 border-b"
			>
				<span>Settings</span>
				<span aria-hidden="true">/</span>
				<span>Appearance</span>
			</nav>
			<h1 className="m-0 text-lg font-semibold">Appearance</h1>
			{Array.from({ length: 12 }, (_, index) => (
				<p key={index} className="m-0 border-b py-2">
					Appearance setting {index + 1}
				</p>
			))}
		</div>
	</DashboardFullPage>
);

const meta: Meta<typeof DashboardLayout> = {
	title: "modules/dashboard/DashboardLayout",
	component: DashboardLayout,
	decorators: [withAuthProvider, withDashboardProvider, withProxyProvider()],
	beforeEach: mockEmptyInbox,
	parameters: {
		layout: "fullscreen",
		pixel: { matrix: pixelWithTablet },
		user: MockUserOwner,
		permissions: MockPermissions,
		reactRouter: reactRouterParameters({
			location: { path: "/" },
			routing: reactRouterOutlet({ path: "/" }, pageContent),
		}),
		queries: [
			{ key: buildInfoKey, data: MockBuildInfo },
			{ key: updateCheckQueryKey, data: MockUpdateCheck },
			{ key: HEALTH_QUERY_KEY, data: MockHealth },
			{
				key: organizationsPermissions([MockDefaultOrganization.id]).queryKey,
				data: { [MockDefaultOrganization.id]: MockNoOrganizationPermissions },
			},
			{ key: deploymentStatsQueryKey, data: MockDeploymentStats },
		],
	},
};

export default meta;
type Story = StoryObj<typeof DashboardLayout>;

export const Default: Story = {};

export const ForMember: Story = {
	parameters: {
		user: MockUserMember,
		permissions: MockNoPermissions,
	},
};

export const UpdateAvailable: Story = {
	parameters: {
		queries: [
			{ key: buildInfoKey, data: MockBuildInfo },
			{ key: updateCheckQueryKey, data: outdatedUpdateCheck },
			{ key: HEALTH_QUERY_KEY, data: MockHealth },
			{ key: deploymentStatsQueryKey, data: MockDeploymentStats },
		],
	},
	beforeEach: () => {
		localStorage.removeItem("dismissedVersion");
	},
	play: async () => {
		const notice = await screen.findByTestId("update-check-notice");
		await expect(notice).toBeVisible();
		await expect(
			screen.getByText(/Coder v0\.12\.9 is now available/),
		).toBeVisible();
	},
};

export const MobileSettingsBreadcrumbScroll: Story = {
	parameters: {
		features: ["appearance"],
		appearance: {
			announcement_banners: [mockMobileAnnouncementBanner],
		},
		viewport: { defaultViewport: "shortMobile256" },
		pixel: { matrix: pixelWithPhone },
		queries: [
			{ key: buildInfoKey, data: mockMobilePrereleaseBuildInfo },
			{ key: updateCheckQueryKey, data: MockUpdateCheck },
			{ key: HEALTH_QUERY_KEY, data: MockHealth },
			{
				key: organizationsPermissions([MockDefaultOrganization.id]).queryKey,
				data: { [MockDefaultOrganization.id]: MockNoOrganizationPermissions },
			},
			{ key: deploymentStatsQueryKey, data: MockDeploymentStats },
		],
		reactRouter: reactRouterParameters({
			location: { path: "/settings" },
			routing: reactRouterOutlet(
				{ path: "/settings" },
				mobileSettingsPageContent,
			),
		}),
	},
};

export const MobileMainKeyboardFocus: Story = {
	...MobileSettingsBreadcrumbScroll,
	play: async ({ canvasElement }) => {
		const scrollRegion = within(canvasElement).getByRole("region", {
			name: "Main content",
		});
		for (
			let count = 0;
			count < 20 && canvasElement.ownerDocument.activeElement !== scrollRegion;
			count += 1
		) {
			await userEvent.tab();
		}
	},
};

export const MobileLicenseBannerScroll: Story = {
	...MobileSettingsBreadcrumbScroll,
	parameters: {
		...MobileSettingsBreadcrumbScroll.parameters,
		appearance: {
			announcement_banners: [],
		},
		entitlementWarnings: ["Your license expires soon."],
	},
};

export const MobileScrolledWithUserMenu: Story = {
	...MobileSettingsBreadcrumbScroll,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const scrollRegion = canvas.getByRole("region", { name: "Main content" });
		scrollRegion.scrollTop = scrollRegion.scrollHeight;
		await userEvent.click(canvas.getByRole("button", { name: /User menu/ }));
	},
};

export const MobileScrolledWithSectionMenu: Story = {
	...MobileSettingsBreadcrumbScroll,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const scrollRegion = canvas.getByRole("region", { name: "Main content" });
		scrollRegion.scrollTop = scrollRegion.scrollHeight;
		await userEvent.click(canvas.getByRole("button", { name: "Workspaces" }));
	},
};

export const SkipToMainContent: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const skipLink = canvas.getByRole("link", {
			name: "Skip to main content",
		});
		const main = canvas.getByRole("main");

		await userEvent.click(skipLink);
		await expect(main).toHaveFocus();
	},
};
