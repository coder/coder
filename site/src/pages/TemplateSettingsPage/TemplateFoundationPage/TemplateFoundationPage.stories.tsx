import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, spyOn, userEvent } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import { getAuthorizationKey } from "#/api/queries/authCheck";
import {
	foundationKey,
	foundationsByOrganizationKey,
} from "#/api/queries/foundations";
import { templateByNameKey } from "#/api/queries/templates";
import type { Foundation } from "#/api/typesGenerated";
import type { FoundationPermissions } from "#/modules/permissions/foundations";
import {
	MockTemplate,
	mockApiError,
	mockAxiosError,
} from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockAttachedTemplate,
	MockFoundation,
	MockFoundationPermissions,
	MockNetworkFoundation,
	MockNeverAppliedFoundation,
} from "#/testHelpers/foundations";
import { withDashboardProvider, withToaster } from "#/testHelpers/storybook";
import { TemplateSettingsLayout } from "../TemplateSettingsLayout";
import TemplateFoundationPage from "./TemplateFoundationPage";

const organization = MockTemplate.organization_name;

const mockFoundationWithOtherOutputs: Foundation = {
	...MockNetworkFoundation,
	outputs: [
		{
			name: "namespace",
			type: "string",
			sensitive: false,
			value: "coder-network",
		},
		{
			name: "cluster_endpoint",
			type: ["object", { host: "string", port: "number" }],
			sensitive: false,
			value: { host: "cluster.example.com", port: 6443 },
		},
	],
};

const mockPermissionsWithoutAttach: FoundationPermissions = {
	...MockFoundationPermissions,
	canAttachFoundation: false,
};

const templateByNameQueryKey = templateByNameKey("default", MockTemplate.name);

const templatePermissionsKey = getAuthorizationKey({
	checks: {
		canUpdateTemplate: {
			object: { resource_type: "template", resource_id: MockTemplate.id },
			action: "update",
		},
	},
});

const organizationFoundationsKey = foundationsByOrganizationKey(organization);

const meta = {
	title: "pages/TemplateSettingsPage/TemplateFoundationPage",
	component: TemplateSettingsLayout,
	decorators: [withToaster, withDashboardProvider],
	parameters: {
		layout: "fullscreen",
		experiments: ["foundations"],
		reactRouter: reactRouterParameters({
			location: {
				path: "/templates/:template/settings/foundation",
				pathParams: { template: MockTemplate.name },
			},
			routing: {
				path: "/templates/:template/settings",
				useStoryElement: true,
				children: [{ path: "foundation", element: <TemplateFoundationPage /> }],
			},
		}),
		queries: [
			{ key: templateByNameQueryKey, data: MockAttachedTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: organizationFoundationsKey,
				data: [MockFoundation, mockFoundationWithOtherOutputs],
			},
			{
				key: foundationKey(organization, MockFoundation.id),
				data: MockFoundation,
			},
			{
				key: foundationKey(organization, mockFoundationWithOtherOutputs.id),
				data: mockFoundationWithOtherOutputs,
			},
		],
	},
} satisfies Meta<typeof TemplateSettingsLayout>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Attached: Story = {};

export const NotAttached: Story = {
	parameters: {
		queries: [
			{ key: templateByNameQueryKey, data: MockTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: organizationFoundationsKey,
				data: [MockFoundation, mockFoundationWithOtherOutputs],
			},
		],
	},
};

export const NoFoundations: Story = {
	parameters: {
		queries: [
			{ key: templateByNameQueryKey, data: MockTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{ key: organizationFoundationsKey, data: [] },
		],
	},
};

export const ConfirmSwitch: Story = {
	play: async () => {
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("combobox", { name: "Foundation" }),
		);
		await user.click(await screen.findByRole("option", { name: "network" }));
		await user.click(await screen.findByRole("button", { name: "Save" }));
	},
};

export const ConfirmDetach: Story = {
	play: async () => {
		const user = userEvent.setup();
		await user.click(await screen.findByRole("button", { name: "Detach" }));
	},
};

export const NoAppliedBuild: Story = {
	parameters: {
		queries: [
			{ key: templateByNameQueryKey, data: MockAttachedTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: organizationFoundationsKey,
				data: [MockNeverAppliedFoundation, mockFoundationWithOtherOutputs],
			},
			{
				key: foundationKey(organization, MockFoundation.id),
				data: MockNeverAppliedFoundation,
			},
		],
	},
};

export const WithoutAttachPermission: Story = {
	parameters: {
		queries: [
			{ key: templateByNameQueryKey, data: MockAttachedTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: mockPermissionsWithoutAttach },
			{
				key: organizationFoundationsKey,
				data: [MockFoundation, mockFoundationWithOtherOutputs],
			},
			{
				key: foundationKey(organization, MockFoundation.id),
				data: MockFoundation,
			},
		],
	},
};

export const UnreadableFoundation: Story = {
	parameters: {
		queries: [
			{ key: templateByNameQueryKey, data: MockAttachedTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: organizationFoundationsKey,
				data: [mockFoundationWithOtherOutputs],
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundation").mockRejectedValue(
			mockAxiosError({ status: 404, message: "Resource not found." }),
		);
	},
};

export const CurrentFoundationLoadError: Story = {
	parameters: {
		queries: [
			{ key: templateByNameQueryKey, data: MockAttachedTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: organizationFoundationsKey,
				data: [mockFoundationWithOtherOutputs],
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundation").mockRejectedValue(
			mockAxiosError({
				status: 500,
				message: "Unable to read the foundation.",
			}),
		);
	},
};

export const Loading: Story = {
	parameters: {
		queries: [
			{ key: templateByNameQueryKey, data: MockAttachedTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationKey(organization, MockFoundation.id),
				data: MockFoundation,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundations").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const LoadError: Story = {
	parameters: {
		queries: [
			{ key: templateByNameQueryKey, data: MockAttachedTemplate },
			{ key: templatePermissionsKey, data: { canUpdateTemplate: true } },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationKey(organization, MockFoundation.id),
				data: MockFoundation,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundations").mockRejectedValue(
			mockApiError({ message: "Unable to list the foundations." }),
		);
	},
};
