import type { Meta, StoryObj } from "@storybook/react-vite";
import dayjs from "dayjs";
import { expect, screen, userEvent, waitFor, within } from "storybook/test";
import { getWorkspaceQuotaQueryKey } from "#/api/queries/workspaceQuota";
import type { Workspace, WorkspaceQuota } from "#/api/typesGenerated";
import {
	MockOrganization,
	MockTemplate,
	MockTemplateVersion,
	MockUserOwner,
	MockWorkspace,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { WorkspaceTopbar } from "./WorkspaceTopbar";

// We want a workspace without a deadline to not pollute the screenshot. Also
// want to make sure that the workspace is synced to our other mock values
const baseWorkspace: Workspace = {
	...MockWorkspace,
	organization_name: MockOrganization.name,
	organization_id: MockOrganization.id,
	latest_build: {
		...MockWorkspace.latest_build,
		deadline: undefined,
	},
};

const meta: Meta<typeof WorkspaceTopbar> = {
	title: "pages/WorkspacePage/WorkspaceTopbar",
	component: WorkspaceTopbar,
	decorators: [withAuthProvider, withDashboardProvider],
	args: {
		workspace: baseWorkspace,
		template: MockTemplate,
		latestVersion: MockTemplateVersion,
		permissions: {
			readWorkspace: true,
			shareWorkspace: true,
			updateWorkspace: true,
			updateWorkspaceVersion: true,
			deleteFailedWorkspace: true,
		},
	},
	parameters: {
		layout: "fullscreen",
		features: ["advanced_template_scheduling"],
		user: MockUserOwner,
	},
};

export default meta;
type Story = StoryObj<typeof WorkspaceTopbar>;

export const Example: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const backLink = canvas.getByRole("link", { name: "Back to workspaces" });
		await expect(backLink).toBeVisible();
		await expect(backLink).toHaveAttribute("aria-label", "Back to workspaces");
	},
};

export const Outdated: Story = {
	args: {
		workspace: {
			...baseWorkspace,
			outdated: true,
		},
	},
};

export const ReadyWithDeadline: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			latest_build: {
				...MockWorkspace.latest_build,
				get deadline() {
					return dayjs().add(8, "hour").toISOString();
				},
			},
		},
	},
};

export const Connected: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			get last_used_at() {
				return new Date().toISOString();
			},
			latest_build: {
				...MockWorkspace.latest_build,
				get deadline() {
					return dayjs().add(8, "hour").toISOString();
				},
			},
		},
	},
};

export const ConnectedWithMaxDeadlineSoon: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			get last_used_at() {
				return new Date().toISOString();
			},
			latest_build: {
				...MockWorkspace.latest_build,
				get deadline() {
					return dayjs().add(1, "hour").toISOString();
				},
				get max_deadline() {
					return dayjs().add(1, "hour").toISOString();
				},
				deadline_change: {
					reason: "user_changed",
					get changed_at() {
						return dayjs().subtract(5, "minute").toISOString();
					},
					changed_by: MockUserOwner,
					sources: [],
				},
			},
		},
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.hover(
			canvas.getByRole("link", { name: "Required to stop soon" }),
		);
		await screen.findByRole("tooltip");
	},
};

export const Dormant: Story = {
	args: {
		workspace: {
			...baseWorkspace,
			deleting_at: new Date("2024/01/01").toISOString(),
			latest_build: {
				...baseWorkspace.latest_build,
				status: "failed",
			},
		},
	},
};

export const WithExceededDeadline: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			latest_build: {
				...MockWorkspace.latest_build,
				deadline: MockWorkspace.latest_build.deadline,
			},
		},
	},
};

export const WithApproachingDeadline: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			latest_build: {
				...MockWorkspace.latest_build,
				get deadline() {
					return dayjs().add(30, "minute").toISOString();
				},
			},
		},
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.hover(canvas.getByRole("link", { name: /^Stop in / }));
		await screen.findByRole("tooltip");
	},
};

export const WithFarAwayDeadline: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			latest_build: {
				...MockWorkspace.latest_build,
				get deadline() {
					return dayjs().add(8, "hour").toISOString();
				},
			},
		},
	},
	play: WithApproachingDeadline.play,
};

export const WithFarAwayDeadlineRequiredByTemplate: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			latest_build: {
				...MockWorkspace.latest_build,
				get deadline() {
					return dayjs().add(8, "hour").toISOString();
				},
			},
		},
		template: {
			...MockTemplate,
			allow_user_autostop: false,
		},
	},
	play: WithApproachingDeadline.play,
};

/** Shows which activity extended the workspace deadline. */
export const WithDeadlineExtendedByActivity: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			latest_build: {
				...MockWorkspace.latest_build,
				get deadline() {
					return dayjs().add(55, "minute").toISOString();
				},
				deadline_change: {
					reason: "activity",
					get changed_at() {
						return dayjs().subtract(2, "minute").toISOString();
					},
					changed_by: null,
					sources: [{ type: "chat_heartbeat", display_name: "Coder Agents" }],
				},
			},
		},
	},
	play: WithApproachingDeadline.play,
};

/** Turning off user autostop leaves the template's required stop in effect. */
export const WithAutostopDisabled: Story = {
	args: {
		workspace: {
			...MockWorkspace,
			ttl_ms: undefined,
			latest_build: {
				...MockWorkspace.latest_build,
				get deadline() {
					return dayjs().add(8, "hour").toISOString();
				},
				get max_deadline() {
					return this.deadline;
				},
				deadline_change: {
					reason: "autostop_disabled",
					get changed_at() {
						return dayjs().subtract(5, "minute").toISOString();
					},
					changed_by: MockUserOwner,
					sources: [],
				},
			},
		},
	},
	play: WithApproachingDeadline.play,
};

export const WithQuotaNoOrgs: Story = {
	parameters: {
		showOrganizations: false,
		queries: [
			{
				key: getWorkspaceQuotaQueryKey(
					MockOrganization.name,
					MockUserOwner.username,
				),
				data: {
					credits_consumed: 2,
					budget: 40,
				} satisfies WorkspaceQuota,
			},
		],
	},
};

export const WithQuotaWithOrgs: Story = {
	parameters: {
		showOrganizations: true,
		queries: [
			{
				key: getWorkspaceQuotaQueryKey(
					MockOrganization.name,
					MockUserOwner.username,
				),
				data: {
					credits_consumed: 2,
					budget: 40,
				} satisfies WorkspaceQuota,
			},
		],
	},
};

export const WorkspaceBreadcrumbFocused: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		canvas.getByRole("button", { name: baseWorkspace.name }).focus();
	},
};

export const TemplateInfoPopover: Story = {
	play: async ({ canvasElement, step }) => {
		const canvas = within(canvasElement);

		await step("activate hover trigger", async () => {
			await userEvent.click(canvas.getByText(baseWorkspace.name));
			await waitFor(() =>
				expect(screen.getByRole("dialog")).toHaveTextContent(
					MockTemplate.display_name,
				),
			);
		});
	},
};

export const TemplateInfoPopoverWithoutDisplayName: Story = {
	args: {
		workspace: {
			...baseWorkspace,
			template_display_name: "",
		},
	},
	play: async ({ canvasElement, step }) => {
		const canvas = within(canvasElement);

		await step("activate hover trigger", async () => {
			await userEvent.click(canvas.getByText(baseWorkspace.name));
			await waitFor(() =>
				expect(screen.getByRole("dialog")).toHaveTextContent(MockTemplate.name),
			);
		});
	},
};
