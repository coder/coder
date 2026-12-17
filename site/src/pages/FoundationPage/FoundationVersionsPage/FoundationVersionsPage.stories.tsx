import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import {
	foundationBuildKey,
	foundationKey,
	foundationVersionsKey,
} from "#/api/queries/foundations";
import type { Foundation } from "#/api/typesGenerated";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import {
	MockOrganization,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationFirstVersion,
	MockFoundationPermissions,
	MockFoundationVersion,
	MockFoundationVersionsFirstPage,
	MockFoundationWithoutVersion,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import FoundationVersionsPage from "./FoundationVersionsPage";

const now = new Date("2026-12-16T12:00:00Z");
const organization = MockOrganization.name;
const name = MockFoundation.name;

const meta: Meta<typeof FoundationLayout> = {
	title: "pages/FoundationPage/FoundationVersionsPage",
	component: FoundationLayout,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		reactRouter: reactRouterParameters({
			location: {
				path: "/foundations/:organization/:foundation/versions",
				pathParams: { organization, foundation: name },
			},
			routing: reactRouterOutlet(
				{ path: "/foundations/:organization/:foundation" },
				{ path: "versions", element: <FoundationVersionsPage now={now} /> },
			),
		}),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationLayout>;

const mockVersions = {
	pages: [[MockFoundationVersion, MockFoundationFirstVersion]],
	pageParams: [0],
};

export const LatestAndApplied: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionsKey(organization, name),
				data: mockVersions,
			},
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuild,
			},
		],
	},
};

export const RowMenu: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{ key: foundationVersionsKey(organization, name), data: mockVersions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuild,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const table = await within(canvasElement).findByRole("table", {
			name: "Versions",
		});
		const [firstRowMenu] = within(table).getAllByRole("button", {
			name: "Open menu",
		});
		await userEvent.click(firstRowMenu);
	},
};

export const Empty: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockFoundationWithoutVersion,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionsKey(organization, name),
				data: { pages: [[]], pageParams: [0] },
			},
		],
	},
};

export const Loading: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationVersions").mockReturnValue(
			new Promise(() => {}),
		);
		spyOn(API.experimental, "getFoundationBuild").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const LoadError: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuild,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationVersions").mockRejectedValue(
			mockApiError({ message: "Unable to list the versions." }),
		);
	},
};

const mockFoundationWithFullPage: Foundation = {
	...MockFoundation,
	latest_version_id: MockFoundationVersionsFirstPage[0].id,
};

export const FullPage: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationWithFullPage,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionsKey(organization, name),
				data: { pages: [MockFoundationVersionsFirstPage], pageParams: [0] },
			},
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuild,
			},
		],
	},
};

export const AppliedBuildLoadError: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionsKey(organization, name),
				data: mockVersions,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuild").mockRejectedValue(
			mockApiError({ message: "Unable to read the applied build." }),
		);
	},
};
