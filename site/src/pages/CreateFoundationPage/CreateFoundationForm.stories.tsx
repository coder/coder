import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import {
	MockOrganization,
	MockOrganization2,
	mockApiError,
} from "#/testHelpers/entities";
import { CreateFoundationForm } from "./CreateFoundationForm";

const meta: Meta<typeof CreateFoundationForm> = {
	title: "pages/CreateFoundationPage",
	component: CreateFoundationForm,
	args: {
		organizations: [MockOrganization],
		showOrganizations: false,
		error: undefined,
		isSubmitting: false,
		onSubmit: fn(),
		onCancel: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof CreateFoundationForm>;

export const Default: Story = {};

export const WithOrganizations: Story = {
	args: {
		organizations: [MockOrganization, MockOrganization2],
		showOrganizations: true,
	},
};

export const WithErrors: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const user = userEvent.setup();
		await user.type(canvas.getByLabelText(/^name/i), "shared_services");
		await user.type(canvas.getByLabelText("Tag key"), "scope");
		await user.type(canvas.getByLabelText("Tag value"), "organization");
		await user.click(canvas.getByRole("button", { name: "Add tag" }));
		await user.click(canvas.getByRole("button", { name: "Create foundation" }));
	},
};

export const WithApiError: Story = {
	args: {
		error: mockApiError({ message: "Unable to create the foundation." }),
	},
};

export const WithNameTaken: Story = {
	args: {
		error: mockApiError({
			message:
				'A foundation named "network" already exists in the organization.',
			validations: [
				{
					field: "name",
					detail: "This value is already in use and should be unique.",
				},
			],
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const user = userEvent.setup();
		await user.type(canvas.getByLabelText(/^name/i), "network");
		await user.click(canvas.getByRole("button", { name: "Create foundation" }));
	},
};

export const Submitting: Story = {
	args: { isSubmitting: true },
};
