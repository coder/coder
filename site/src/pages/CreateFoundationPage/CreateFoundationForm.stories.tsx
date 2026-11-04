import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import {
	MockDefaultOrganization,
	MockOrganization2,
	mockApiError,
} from "#/testHelpers/entities";
import { CreateFoundationForm } from "./CreateFoundationForm";

const meta: Meta<typeof CreateFoundationForm> = {
	title: "pages/CreateFoundationPage/CreateFoundationForm",
	component: CreateFoundationForm,
	args: {
		showOrganizationPicker: false,
		organizations: [MockDefaultOrganization],
		organization: MockDefaultOrganization,
		onOrganizationChange: fn(),
		canApply: true,
		upload: {
			file: undefined,
			isUploading: false,
			onUpload: fn(),
			onRemove: fn(),
		},
		isSubmitting: false,
		error: undefined,
		onSubmit: fn(),
		onCancel: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof CreateFoundationForm>;

export const Default: Story = {};

export const WithOrganizationPicker: Story = {
	args: {
		showOrganizationPicker: true,
		organizations: [MockDefaultOrganization, MockOrganization2],
		organization: null,
	},
};

export const MissingOrganization: Story = {
	args: WithOrganizationPicker.args,
	// Submits without an organization so the screenshot shows its error.
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.type(
			canvas.getByRole("textbox", { name: /^name/i }),
			"build-cache",
		);
		await userEvent.click(
			canvas.getByRole("button", { name: "Create foundation" }),
		);
	},
};

export const CheckingApplyPermission: Story = {
	args: { canApply: undefined },
};

export const WithoutApplyPermission: Story = {
	args: { canApply: false },
	// Focuses the locked switch so the screenshot shows why it is locked.
	play: ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("switch", { name: /prevent destroy/i })
			.focus();
	},
};

export const Uploading: Story = {
	args: {
		upload: {
			file: new File([""], "foundation.tar"),
			isUploading: true,
			onUpload: fn(),
			onRemove: fn(),
		},
	},
};

export const WithUploadedFile: Story = {
	args: {
		upload: {
			file: new File([""], "foundation.tar"),
			isUploading: false,
			onUpload: fn(),
			onRemove: fn(),
		},
	},
};

export const Submitting: Story = {
	args: { isSubmitting: true },
};

export const WithError: Story = {
	args: {
		error: mockApiError({
			message:
				"Creating a foundation without destroy protection requires permission to apply the foundation.",
			detail:
				"Destroy protection guards workspaces that depend on the foundation, so changing it takes the same permission as Destroy.",
		}),
	},
};

export const WithNameError: Story = {
	args: {
		error: mockApiError({
			message: 'Foundation with name "shared-network" already exists.',
			validations: [
				{
					field: "name",
					detail: "This value is already in use and should be unique.",
				},
			],
		}),
	},
	// API validation errors show once the field is touched.
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const name = canvas.getByRole("textbox", { name: /^name/i });
		await userEvent.type(name, "shared-network");
		await userEvent.tab();
	},
};
