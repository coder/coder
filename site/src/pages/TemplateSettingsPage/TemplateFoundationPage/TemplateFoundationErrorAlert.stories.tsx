import type { Meta, StoryObj } from "@storybook/react-vite";
import { MockFoundation, mockApiError } from "#/testHelpers/entities";
import { TemplateFoundationErrorAlert } from "./TemplateFoundationErrorAlert";

const meta: Meta<typeof TemplateFoundationErrorAlert> = {
	title: "pages/TemplateSettingsPage/TemplateFoundationErrorAlert",
	component: TemplateFoundationErrorAlert,
};

export default meta;
type Story = StoryObj<typeof TemplateFoundationErrorAlert>;

export const Forbidden: Story = {
	args: {
		error: {
			...mockApiError({
				message: "Forbidden.",
				detail:
					"Changing a template's foundation requires permission to update the template and to use the foundation.",
			}),
			status: 403,
		},
	},
};

export const BeingDestroyed: Story = {
	args: {
		error: {
			...mockApiError({
				message: `Foundation "${MockFoundation.name}" is being destroyed.`,
				detail:
					"Templates can't be attached to a foundation while a Destroy runs.",
			}),
			status: 409,
		},
	},
};

export const NotFound: Story = {
	args: {
		error: {
			...mockApiError({
				message: `Foundation ${MockFoundation.id} does not exist.`,
			}),
			status: 404,
		},
	},
};

export const DifferentOrganization: Story = {
	args: {
		error: {
			...mockApiError({
				message: `Foundation "${MockFoundation.name}" belongs to a different organization.`,
			}),
			status: 400,
		},
	},
};

export const UnexpectedError: Story = {
	args: {
		error: mockApiError({
			message: "Internal error updating template foundation.",
		}),
	},
};
