import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, spyOn, userEvent } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import { foundationBuildKey, foundationKey } from "#/api/queries/foundations";
import type { Foundation } from "#/api/typesGenerated";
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
	MockFoundationPermissions,
	MockFoundationRunningApplyBuild,
	MockUnprotectedFoundation,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import FoundationSettingsPage from "./FoundationSettingsPage";

const organization = MockOrganization.name;
const name = MockFoundation.name;

const mockPermissionsWithoutApply: FoundationPermissions = {
	...MockFoundationPermissions,
	canApplyFoundation: false,
};
const mockPermissionsWithoutUpdate: FoundationPermissions = {
	...MockFoundationPermissions,
	canUpdateFoundation: false,
};
const mockPermissionsWithoutAttach: FoundationPermissions = {
	...MockFoundationPermissions,
	canAttachFoundation: false,
};

const meta: Meta<typeof FoundationLayout> = {
	title: "pages/FoundationPage/FoundationSettingsPage",
	component: FoundationLayout,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		reactRouter: reactRouterParameters({
			location: {
				path: "/foundations/:organization/:foundation/settings",
				pathParams: { organization, foundation: name },
			},
			routing: reactRouterOutlet(
				{ path: "/foundations/:organization/:foundation" },
				{ path: "settings", element: <FoundationSettingsPage /> },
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
		],
	},
};

export const WithoutApply: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{
				key: foundationPermissionsKey,
				data: mockPermissionsWithoutApply,
			},
		],
	},
};

export const DeleteOnly: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockUnprotectedFoundation,
			},
			{
				key: foundationPermissionsKey,
				data: mockPermissionsWithoutUpdate,
			},
		],
	},
};

const mockFoundationInProgress: Foundation = {
	...MockUnprotectedFoundation,
	in_progress_build_id: MockFoundationRunningApplyBuild.id,
};

export const DeleteDisabledForBuildInProgress: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationInProgress,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationRunningApplyBuild.id,
				),
				data: MockFoundationRunningApplyBuild,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuild").mockResolvedValue(
			MockFoundationRunningApplyBuild,
		);
	},
};

export const DeleteDialog: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockUnprotectedFoundation,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	play: async () => {
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("button", { name: "Delete this foundation" }),
		);
	},
};

export const DeleteDialogWithoutApply: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockUnprotectedFoundation,
			},
			{
				key: foundationPermissionsKey,
				data: mockPermissionsWithoutApply,
			},
		],
	},
	play: async () => {
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("button", { name: "Delete this foundation" }),
		);
	},
};

export const DeleteDialogWithoutAttach: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockUnprotectedFoundation,
			},
			{
				key: foundationPermissionsKey,
				data: mockPermissionsWithoutAttach,
			},
		],
	},
	play: async () => {
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("button", { name: "Delete this foundation" }),
		);
	},
};

const mockIncompleteStateFoundation: Foundation = {
	...MockUnprotectedFoundation,
	status: "failed",
	state_build_id: undefined,
	state_may_be_incomplete: true,
	templates: undefined,
};

export const DeleteDialogIncompleteStateWithoutApply: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockIncompleteStateFoundation,
			},
			{
				key: foundationPermissionsKey,
				data: mockPermissionsWithoutApply,
			},
		],
	},
	play: async () => {
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("button", { name: "Delete this foundation" }),
		);
	},
};

export const DeleteRefused: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockUnprotectedFoundation,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "deleteFoundation").mockRejectedValue(
			mockApiError({
				message: "Templates are attached to this foundation.",
				detail:
					"Templates: test-template-kubernetes-dev, test-template-python-agents. Set force to true to delete the foundation and detach them.",
			}),
		);
	},
	play: async () => {
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("button", { name: "Delete this foundation" }),
		);
		await user.type(
			screen.getByLabelText("Name of the foundation to delete"),
			name,
		);
		await user.click(screen.getByRole("button", { name: "Delete" }));
	},
};

export const SaveRefused: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "updateFoundation").mockRejectedValue(
			mockApiError({
				message: "A foundation with that name already exists.",
				detail: "Pick another name.",
			}),
		);
	},
	play: async () => {
		const user = userEvent.setup();
		const displayName = await screen.findByLabelText("Display name");
		await user.clear(displayName);
		await user.type(displayName, "Platform services");
		await user.click(screen.getByRole("button", { name: "Save" }));
	},
};
