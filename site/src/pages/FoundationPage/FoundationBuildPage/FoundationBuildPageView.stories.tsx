import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import {
	reactRouterNestedAncestors,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { foundationKey } from "#/api/queries/foundations";
import type { FoundationBuild } from "#/api/typesGenerated";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import { MockOrganization, MockUserOwner } from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationApplyLogs,
	MockFoundationPermissions,
	MockFoundationPlanBuild,
	MockFoundationPlanLogs,
	MockFoundationRunningPlanBuild,
	MockFoundationVersion,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { FoundationBuildPageView } from "./FoundationBuildPageView";

const now = new Date("2026-12-16T12:00:00Z");
const organization = MockOrganization.name;
const name = MockFoundation.name;

const meta: Meta<typeof FoundationBuildPageView> = {
	title: "pages/FoundationPage/FoundationBuildPageView",
	component: FoundationBuildPageView,
	decorators: [withDashboardProvider, withAuthProvider],
	args: {
		organizationName: organization,
		foundationName: name,
		error: undefined,
		version: { data: MockFoundationVersion, error: null },
		logsFailed: false,
		canCancel: true,
		isCanceling: false,
		onCancel: fn(),
		onForceCancel: fn(),
		now,
	},
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
		reactRouter: reactRouterParameters({
			location: {
				pathParams: { organization, foundation: name, buildNumber: "14" },
			},
			routing: reactRouterNestedAncestors({ path: "builds/:buildNumber" }, [
				{
					path: "/foundations/:organization/:foundation",
					element: <FoundationLayout />,
				},
			]),
		}),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationBuildPageView>;

export const RunningPlan: Story = {
	args: {
		build: MockFoundationRunningPlanBuild,
		logs: MockFoundationPlanLogs.slice(0, 4),
	},
};

export const LogsFailed: Story = {
	args: {
		build: MockFoundationRunningPlanBuild,
		logs: [],
		logsFailed: true,
	},
};

export const QueuedPlan: Story = {
	args: {
		build: {
			...MockFoundationRunningPlanBuild,
			last_heartbeat_at: undefined,
			job: {
				...MockFoundationRunningPlanBuild.job,
				status: "pending",
				worker_id: undefined,
				started_at: undefined,
			},
		},
		logs: undefined,
	},
};

const cancelingApply: FoundationBuild = {
	...MockFoundationApplyBuild,
	id: "test-foundation-build-15",
	build_number: 15,
	foundation_version_id: MockFoundationVersion.id,
	foundation_version_name: MockFoundationVersion.name,
	plan_build_id: MockFoundationPlanBuild.id,
	created_at: "2026-12-16T11:59:58Z",
	last_heartbeat_at: "2026-12-16T11:59:50Z",
	job: {
		...MockFoundationApplyBuild.job,
		status: "canceling",
		started_at: "2026-12-16T11:59:58Z",
		completed_at: undefined,
	},
};

export const CancelingApply: Story = {
	args: {
		build: cancelingApply,
		logs: MockFoundationApplyLogs.slice(0, 2),
	},
};

export const ForceCancelDialog: Story = {
	args: CancelingApply.args,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Force cancel" }),
		);
	},
};

export const SucceededApply: Story = {
	args: {
		build: {
			...cancelingApply,
			job: {
				...cancelingApply.job,
				status: "succeeded",
				completed_at: "2026-12-16T12:00:04Z",
			},
		},
		logs: MockFoundationApplyLogs,
	},
};

export const VersionLoadError: Story = {
	args: {
		build: MockFoundationPlanBuild,
		version: {
			data: undefined,
			error: new Error("Unable to read the version."),
		},
		logs: MockFoundationPlanLogs,
	},
};
