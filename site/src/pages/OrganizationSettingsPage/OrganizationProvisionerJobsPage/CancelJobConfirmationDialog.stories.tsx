import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, waitFor, within } from "storybook/test";
import type { Response } from "#/api/typesGenerated";
import { MockProvisionerJob } from "#/testHelpers/entities";
import { MockFoundationApplyBuild } from "#/testHelpers/foundations";
import { withToaster } from "#/testHelpers/storybook";
import { CancelJobConfirmationDialog } from "./CancelJobConfirmationDialog";

const meta: Meta<typeof CancelJobConfirmationDialog> = {
	title: "pages/OrganizationProvisionerJobsPage/CancelJobConfirmationDialog",
	component: CancelJobConfirmationDialog,
	args: {
		open: true,
		onClose: fn(),
		cancelProvisionerJob: fn(),
		job: {
			...MockProvisionerJob,
			status: "running",
		},
	},
};

export default meta;
type Story = StoryObj<typeof CancelJobConfirmationDialog>;

export const Idle: Story = {};

export const FoundationJob: Story = {
	args: {
		job: {
			...MockFoundationApplyBuild.job,
			status: "running",
		},
	},
};

export const OnCancel: Story = {
	parameters: {
		pixel: { exclude: true },
	},
	play: async ({ canvasElement, args }) => {
		const user = userEvent.setup();
		const body = within(canvasElement.ownerDocument.body);
		const cancelButton = body.getByRole("button", { name: "Cancel" });
		user.click(cancelButton);
		await waitFor(() => {
			expect(args.onClose).toHaveBeenCalledTimes(1);
		});
	},
};

export const OnConfirmSuccess: Story = {
	parameters: {
		pixel: { exclude: true },
	},
	decorators: [withToaster],
	play: async ({ canvasElement, args }) => {
		const user = userEvent.setup();
		const body = within(canvasElement.ownerDocument.body);
		const confirmButton = body.getByRole("button", { name: "Confirm" });

		user.click(confirmButton);
		await waitFor(() => {
			body.getByText(/canceled successfully/);
		});
		expect(args.cancelProvisionerJob).toHaveBeenCalledTimes(1);
		expect(args.cancelProvisionerJob).toHaveBeenCalledWith(args.job);
		expect(args.onClose).toHaveBeenCalledTimes(1);
	},
};

export const OnConfirmFailure: Story = {
	parameters: {
		pixel: { exclude: true },
	},
	decorators: [withToaster],
	args: {
		cancelProvisionerJob: fn(() => {
			throw new Error("API Error");
		}),
	},
	play: async ({ canvasElement, args }) => {
		const user = userEvent.setup();
		const body = within(canvasElement.ownerDocument.body);
		const confirmButton = body.getByRole("button", { name: "Confirm" });

		user.click(confirmButton);
		await waitFor(() => {
			body.getByText(/Failed to cancel provisioner job/);
		});
		expect(args.cancelProvisionerJob).toHaveBeenCalledTimes(1);
		expect(args.cancelProvisionerJob).toHaveBeenCalledWith(args.job);
		expect(args.onClose).toHaveBeenCalledTimes(0);
	},
};

export const Confirming: Story = {
	args: {
		cancelProvisionerJob: fn(() => new Promise<Response>(() => {})),
	},
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const body = within(canvasElement.ownerDocument.body);
		const confirmButton = body.getByRole("button", { name: "Confirm" });
		user.click(confirmButton);
	},
};
