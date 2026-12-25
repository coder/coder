import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import { organizationRolesQueryKey, rolesQueryKey } from "#/api/queries/roles";
import { getDefaultFilterProps } from "#/components/Filter/storyHelpers";
import { mockSuccessResult } from "#/components/PaginationWidget/PaginationContainer.mocks";
import type { UsePaginatedQueryResult } from "#/hooks/usePaginatedQuery";
import {
	MockAgentsAccessRole,
	MockAuditorRole,
	MockOrganizationAdminRole,
	MockOrganizationMember,
	MockOrganizationMember2,
	MockOrganizationTemplateAdminRole,
	MockOrganizationUserAdminRole,
	MockOwnerRole,
	MockRoleWithOrgPermissions,
	MockTemplateAdminRole,
	MockUserAdminRole,
	MockUserOwner,
	mockApiError,
	mockAxiosError,
} from "#/testHelpers/entities";
import { pixelWithTablet } from "#/testHelpers/pixel";
import { OrganizationMembersPageView } from "./OrganizationMembersPageView";

const mockSupportReaderRole = {
	...MockRoleWithOrgPermissions,
	name: "support-reader",
	display_name: "Support reader",
};

const mockSiteRoles = [
	MockOwnerRole,
	MockUserAdminRole,
	MockTemplateAdminRole,
	MockAuditorRole,
];

const mockOrganizationRoles = [
	MockOrganizationAdminRole,
	MockOrganizationUserAdminRole,
	MockOrganizationTemplateAdminRole,
	MockAgentsAccessRole,
	mockSupportReaderRole,
];

const meta: Meta<typeof OrganizationMembersPageView> = {
	title: "pages/OrganizationMembersPageView",
	component: OrganizationMembersPageView,
	args: {
		error: undefined,
		filterProps: {
			filter: {
				query: "",
				values: {},
				update: () => {},
				debounceUpdate: () => {},
				cancelDebounce: () => {},
				used: false,
			},
		},
		organizationName: "friends",
		membersQuery: {
			...mockSuccessResult,
			totalRecords: 2,
		} as UsePaginatedQueryResult,
		members: [
			{
				...MockOrganizationMember,
				global_roles: [MockOwnerRole, MockUserAdminRole],
				groups: [],
			},
			{ ...MockOrganizationMember2, groups: [] },
		],
		addMembers: () => Promise.resolve(),
		onEditMemberRoles: () => Promise.resolve(),
		isUpdatingMemberRoles: false,
		removeMember: () => Promise.resolve(),
		me: MockUserOwner.id,
		canEditMembers: true,
		canViewMembers: true,
		canViewActivity: false,
	},
};

export default meta;
type Story = StoryObj<typeof OrganizationMembersPageView>;

export const Default: Story = {};

export const Loading: Story = {
	args: {
		members: undefined,
	},
};

export const NoMembers: Story = {
	args: {
		members: [],
		membersQuery: { ...mockSuccessResult, totalRecords: 0 },
	},
};

export const WithError: Story = {
	args: {
		error: "Something went wrong",
	},
};

export const NoEdit: Story = {
	args: {
		canEditMembers: false,
	},
};

export const UpdatingMember: Story = {
	args: {
		isUpdatingMemberRoles: true,
	},
};

export const FiltersOpen: Story = {
	parameters: {
		pixel: { matrix: pixelWithTablet },
		queries: [
			{ key: rolesQueryKey, data: mockSiteRoles },
			{
				key: organizationRolesQueryKey("friends"),
				data: mockOrganizationRoles,
			},
		],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Filters" }),
		);
	},
};

export const RolesFilterOpen: Story = {
	parameters: {
		pixel: { matrix: pixelWithTablet },
		queries: [
			{ key: rolesQueryKey, data: mockSiteRoles },
			{
				key: organizationRolesQueryKey("friends"),
				data: mockOrganizationRoles,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: "Filters" }));
		await userEvent.click(await canvas.findByRole("option", { name: "Roles" }));
		await canvas.findByRole("group", { name: "Organization" });
	},
};

export const RolesFilterSearch: Story = {
	parameters: {
		pixel: { matrix: pixelWithTablet },
		queries: [
			{ key: rolesQueryKey, data: mockSiteRoles },
			{
				key: organizationRolesQueryKey("friends"),
				data: mockOrganizationRoles,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: "Filters" }));
		await userEvent.click(await canvas.findByRole("option", { name: "Roles" }));
		await canvas.findByRole("group", { name: "Organization" });
		await userEvent.type(
			canvas.getByRole("textbox", { name: "Search Roles" }),
			"admin",
		);
	},
};

export const RolesFilterNoMatches: Story = {
	parameters: {
		pixel: { matrix: pixelWithTablet },
		queries: [
			{ key: rolesQueryKey, data: mockSiteRoles },
			{
				key: organizationRolesQueryKey("friends"),
				data: mockOrganizationRoles,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: "Filters" }));
		await userEvent.click(await canvas.findByRole("option", { name: "Roles" }));
		await userEvent.type(
			await canvas.findByRole("textbox", { name: "Search Roles" }),
			"no-such-role",
		);
		await canvas.findByText("No matching options");
	},
};

export const RolesFilterOrganizationAdmin: Story = {
	beforeEach: () => {
		spyOn(API, "getRoles").mockRejectedValue(
			mockAxiosError({ status: 403, message: "Forbidden" }),
		);
	},
	parameters: {
		pixel: { matrix: pixelWithTablet },
		queries: [
			{
				key: organizationRolesQueryKey("friends"),
				data: mockOrganizationRoles,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: "Filters" }));
		await userEvent.click(await canvas.findByRole("option", { name: "Roles" }));
		await canvas.findByRole("group", { name: "Organization" });
	},
};

export const RolesFilterLoadError: Story = {
	beforeEach: () => {
		spyOn(API, "getOrganizationRoles").mockRejectedValue(
			new Error("Failed to load organization roles"),
		);
	},
	parameters: {
		pixel: { matrix: pixelWithTablet },
		queries: [{ key: rolesQueryKey, data: mockSiteRoles }],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: "Filters" }));
		await userEvent.click(await canvas.findByRole("option", { name: "Roles" }));
		await canvas.findByRole("button", { name: "Retry" });
	},
};

export const SelectedFilters: Story = {
	args: {
		filterProps: getDefaultFilterProps({
			query: "status:active org_role:organization-admin service_account:true",
			values: {
				status: "active",
				org_role: "organization-admin",
				service_account: "true",
			},
		}),
	},
	parameters: {
		queries: [
			{ key: rolesQueryKey, data: mockSiteRoles },
			{
				key: organizationRolesQueryKey("friends"),
				data: mockOrganizationRoles,
			},
		],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Filters" }),
		);
	},
};

export const InvalidFilter: Story = {
	args: {
		error: mockApiError({
			message: "Invalid member search query.",
			validations: [
				{ field: "status", detail: "Status must be a valid user status." },
			],
		}),
	},
};
