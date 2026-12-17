import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import {
	foundationKey,
	foundationVersionKey,
	foundationVersionsKey,
} from "#/api/queries/foundations";
import { templateFilesKey } from "#/api/queries/templates";
import type { FoundationPermissions } from "#/modules/permissions/foundations";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import {
	MockOrganization,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationFiles,
	MockFoundationFirstVersion,
	MockFoundationPermissions,
	MockFoundationVersion,
	MockFoundationWithoutVersion,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import FoundationFilesPage from "./FoundationFilesPage";

const organization = MockOrganization.name;
const name = MockFoundation.name;

const mockPermissionsWithoutUpdate: FoundationPermissions = {
	...MockFoundationPermissions,
	canUpdateFoundation: false,
};
const mockVersionPages = {
	pages: [[MockFoundationVersion, MockFoundationFirstVersion]],
	pageParams: [0],
};

const meta: Meta<typeof FoundationLayout> = {
	title: "pages/FoundationPage/FoundationFilesPage",
	component: FoundationLayout,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		reactRouter: reactRouterParameters({
			location: {
				path: "/foundations/:organization/:foundation/files",
				pathParams: { organization, foundation: name },
			},
			routing: reactRouterOutlet(
				{ path: "/foundations/:organization/:foundation" },
				{ path: "files", element: <FoundationFilesPage /> },
			),
		}),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationLayout>;

export const Default: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionsKey(organization, name),
				data: mockVersionPages,
			},
			{
				key: templateFilesKey(MockFoundationVersion.file_id),
				data: MockFoundationFiles,
			},
		],
	},
};

export const WithoutUpdate: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{
				key: foundationPermissionsKey,
				data: mockPermissionsWithoutUpdate,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionsKey(organization, name),
				data: mockVersionPages,
			},
			{
				key: templateFilesKey(MockFoundationVersion.file_id),
				data: MockFoundationFiles,
			},
		],
	},
};

export const FilesLoadError: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionsKey(organization, name),
				data: mockVersionPages,
			},
		],
	},
	beforeEach: () => {
		spyOn(API, "getFile").mockRejectedValue(
			mockApiError({
				message:
					"Resource not found or you do not have access to this resource",
			}),
		);
	},
};

export const VersionsLoadError: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: templateFilesKey(MockFoundationVersion.file_id),
				data: MockFoundationFiles,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationVersions").mockRejectedValue(
			mockApiError({ message: "Unable to list the versions." }),
		);
	},
};

export const NoVersion: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockFoundationWithoutVersion,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
};
