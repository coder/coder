import type { Meta, StoryObj } from "@storybook/react-vite";
import { action } from "storybook/actions";
import { expect, screen, spyOn, userEvent, waitFor } from "storybook/test";
import { API } from "#/api/api";
import { getAuthorizationKey } from "#/api/queries/authCheck";
import { foundationsKey } from "#/api/queries/foundations";
import {
	getProvisionerDaemonsKey,
	permittedOrganizationsKey,
} from "#/api/queries/organizations";
import { foundationUsePermissionChecks } from "#/modules/permissions/foundations";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationNeverApplied,
	MockOrganization2,
	MockTemplate,
	MockTemplateExample,
	MockTemplateVersionVariable1,
	MockTemplateVersionVariable2,
	MockTemplateVersionVariable3,
	MockTemplateVersionVariable4,
	MockTemplateVersionVariable5,
	MockTemplateWithFoundation,
	mockApiError,
} from "#/testHelpers/entities";
import { CreateTemplateForm } from "./CreateTemplateForm";

const meta: Meta<typeof CreateTemplateForm> = {
	title: "pages/CreateTemplatePage/CreateTemplateForm",
	component: CreateTemplateForm,
	args: {
		isSubmitting: false,
		onCancel: action("onCancel"),
	},
};

export default meta;
type Story = StoryObj<typeof CreateTemplateForm>;

export const Upload: Story = {
	args: {
		upload: {
			isUploading: false,
			onRemove: () => {},
			onUpload: () => {},
			file: undefined,
		},
	},
};

export const UploadWithOrgPicker: Story = {
	args: {
		...Upload.args,
		showOrganizationPicker: true,
	},
};

export const StarterTemplate: Story = {
	args: {
		starterTemplate: MockTemplateExample,
	},
};

export const StarterTemplateWithOrgPicker: Story = {
	args: {
		...StarterTemplate.args,
		showOrganizationPicker: true,
	},
};

// Query key used by permittedOrganizations() in the form.
const permittedOrgsKey = permittedOrganizationsKey({
	object: { resource_type: "template" },
	action: "create",
});

export const StarterTemplateWithProvisionerWarning: Story = {
	parameters: {
		queries: [
			{
				key: permittedOrgsKey,
				data: [MockDefaultOrganization, MockOrganization2],
			},
			{
				key: getProvisionerDaemonsKey(MockOrganization2.id),
				data: [],
			},
		],
	},
	args: {
		...StarterTemplate.args,
		showOrganizationPicker: true,
	},
	play: async () => {
		const organizationPicker = screen.getByTestId("organization-autocomplete");
		await userEvent.click(organizationPicker);
		const org2 = await screen.findByText(MockOrganization2.display_name);
		await userEvent.click(org2);
	},
};

export const StarterTemplatePermissionsCheck: Story = {
	parameters: {
		queries: [
			{
				// Only MockDefaultOrganization passes the permission
				// check; MockOrganization2 is filtered out by the
				// permittedOrganizations query.
				key: permittedOrgsKey,
				data: [MockDefaultOrganization],
			},
		],
	},
	args: {
		...StarterTemplate.args,
		showOrganizationPicker: true,
	},
	play: async () => {
		// When only one org passes the permission check, it should be
		// auto-selected in the picker.
		const organizationPicker = screen.getByTestId("organization-autocomplete");
		await waitFor(() =>
			expect(organizationPicker).toHaveTextContent(
				MockDefaultOrganization.display_name,
			),
		);
		await userEvent.click(organizationPicker);
	},
};

export const DuplicateTemplateWithVariables: Story = {
	args: {
		copiedTemplate: MockTemplate,
		variables: [
			MockTemplateVersionVariable1,
			MockTemplateVersionVariable2,
			MockTemplateVersionVariable3,
			MockTemplateVersionVariable4,
			MockTemplateVersionVariable5,
		],
	},
};

export const StarterTemplateWithFoundationPicker: Story = {
	args: {
		...StarterTemplate.args,
		showFoundationPicker: true,
	},
	parameters: {
		queries: [
			{
				key: foundationsKey("default"),
				data: [MockFoundation, MockFoundationNeverApplied],
			},
			{
				key: getAuthorizationKey({
					checks: foundationUsePermissionChecks([
						MockFoundation,
						MockFoundationNeverApplied,
					]),
				}),
				data: {
					[MockFoundation.id]: true,
					[MockFoundationNeverApplied.id]: false,
				},
			},
		],
	},
	// Opens the picker, which disables the foundation the user may not use.
	play: async () => {
		await userEvent.click(
			await screen.findByRole("combobox", { name: "Foundation" }),
		);
	},
};

export const StarterTemplateWithoutFoundations: Story = {
	args: {
		...StarterTemplate.args,
		showFoundationPicker: true,
	},
	parameters: {
		queries: [{ key: foundationsKey("default"), data: [] }],
	},
};

export const StarterTemplateFoundationsError: Story = {
	args: {
		...StarterTemplate.args,
		showFoundationPicker: true,
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundations").mockRejectedValue(
			mockApiError({ message: "Failed to fetch foundations." }),
		);
	},
};

export const StarterTemplateLoadingFoundations: Story = {
	args: {
		...StarterTemplate.args,
		showFoundationPicker: true,
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundations").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const StarterTemplateFoundationPermissionsError: Story = {
	args: {
		...StarterTemplate.args,
		showFoundationPicker: true,
	},
	parameters: {
		queries: [{ key: foundationsKey("default"), data: [MockFoundation] }],
	},
	beforeEach: () => {
		spyOn(API, "checkAuthorization").mockRejectedValue(
			mockApiError({ message: "Failed to check permissions." }),
		);
	},
};

export const UploadWithOrgPickerAndFoundationPicker: Story = {
	args: {
		...Upload.args,
		showOrganizationPicker: true,
		showFoundationPicker: true,
	},
	parameters: {
		queries: [
			{
				key: permittedOrgsKey,
				data: [MockDefaultOrganization, MockOrganization2],
			},
		],
	},
};

export const DuplicateTemplateWithFoundation: Story = {
	args: {
		copiedTemplate: MockTemplateWithFoundation,
		showFoundationPicker: true,
	},
	parameters: {
		queries: [
			{
				key: foundationsKey(MockTemplate.organization_id),
				data: [MockFoundation],
			},
			{
				key: getAuthorizationKey({
					checks: foundationUsePermissionChecks([MockFoundation]),
				}),
				data: { [MockFoundation.id]: true },
			},
		],
	},
};

export const DuplicateTemplateFoundationRejected: Story = {
	args: {
		copiedTemplate: MockTemplateWithFoundation,
		showFoundationPicker: true,
		error: {
			...mockApiError({
				message: "Forbidden.",
				detail: `Importing with foundation "${MockFoundation.name}" requires permission to use it.`,
			}),
			status: 403,
		},
	},
	parameters: {
		queries: [
			{
				key: foundationsKey(MockTemplate.organization_id),
				data: [MockFoundation],
			},
			{
				key: getAuthorizationKey({
					checks: foundationUsePermissionChecks([MockFoundation]),
				}),
				data: { [MockFoundation.id]: false },
			},
		],
	},
};

export const DuplicateTemplateWithUnreadableFoundation: Story = {
	args: {
		copiedTemplate: MockTemplateWithFoundation,
		showFoundationPicker: true,
	},
	parameters: {
		queries: [{ key: foundationsKey(MockTemplate.organization_id), data: [] }],
	},
};
