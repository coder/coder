import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, within } from "storybook/test";
import { Table, TableBody } from "#/components/Table/Table";
import { MockOrganization, MockProvisionerJob } from "#/testHelpers/entities";
import { MockFoundationApplyBuild } from "#/testHelpers/foundations";
import { daysAgo } from "#/utils/time";
import { JobRow } from "./JobRow";

const meta: Meta<typeof JobRow> = {
	title: "pages/OrganizationProvisionerJobsPage/JobRow",
	component: JobRow,
	args: {
		job: {
			...MockProvisionerJob,
			created_at: daysAgo(2),
		},
		organizationName: MockOrganization.name,
		showFoundationLink: false,
	},
	render: (args) => {
		return (
			<Table>
				<TableBody>
					<JobRow {...args} />
				</TableBody>
			</Table>
		);
	},
};

export default meta;
type Story = StoryObj<typeof JobRow>;

export const Close: Story = {};

export const OpenOnClick: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const showMoreButton = canvas.getByRole("button", { name: /show more/i });

		await userEvent.click(showMoreButton);

		const jobId = canvas.getByText(args.job.id);
		expect(jobId).toBeInTheDocument();
	},
};

export const HideOnClick: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);

		const showMoreButton = canvas.getByRole("button", { name: /show more/i });
		await userEvent.click(showMoreButton);

		const hideButton = canvas.getByRole("button", { name: /hide/i });
		await userEvent.click(hideButton);

		const jobId = canvas.queryByText(args.job.id);
		expect(jobId).not.toBeInTheDocument();
	},
};

export const FoundationJobOpen: Story = {
	args: {
		job: {
			...MockFoundationApplyBuild.job,
			status: "running",
			completed_at: undefined,
			created_at: daysAgo(2),
		},
		showFoundationLink: true,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: /show more/i }));
	},
};

export const FoundationJobWithoutLink: Story = {
	args: {
		job: { ...MockFoundationApplyBuild.job, created_at: daysAgo(2) },
	},
};
