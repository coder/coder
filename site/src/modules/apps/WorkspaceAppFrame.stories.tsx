import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	MockUserOwner,
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceApp,
} from "#/testHelpers/entities";
import { withAuthProvider, withProxyProvider } from "#/testHelpers/storybook";
import { WorkspaceAppFrame, WorkspaceIframe } from "./WorkspaceAppFrame";
import type { WorkspaceAppWithAgent } from "./workspaceApps";

const meta: Meta<typeof WorkspaceAppFrame> = {
	title: "modules/apps/WorkspaceAppFrame",
	component: WorkspaceAppFrame,
	decorators: [withAuthProvider, withProxyProvider()],
	parameters: {
		layout: "fullscreen",
		user: MockUserOwner,
	},
	args: {
		workspace: MockWorkspace,
		app: buildWorkspaceApp(),
		active: true,
	},
};

export default meta;
type Story = StoryObj<typeof meta>;

export const Unhealthy: Story = {
	args: {
		app: buildWorkspaceApp({ health: "unhealthy" }),
	},
};

const blockedAppSrc =
	"https://code-server--main--workspace--alice.apps.example.com:8443/";
const coderPolicy = "frame-src 'self'; report-uri /api/v2/csp/reports";
const proxyPolicy = "frame-src 'self'";

export const BlockedByCoderPolicy: Story = {
	render: () => <WorkspaceIframe src={blockedAppSrc} title="code-server" />,
	play: () => {
		reportFrameBlock(coderPolicy);
	},
};

export const BlockedByBothPolicies: Story = {
	render: () => <WorkspaceIframe src={blockedAppSrc} title="code-server" />,
	play: () => {
		reportFrameBlock(proxyPolicy);
		reportFrameBlock(coderPolicy);
	},
};

function reportFrameBlock(originalPolicy: string) {
	document.dispatchEvent(
		new SecurityPolicyViolationEvent("securitypolicyviolation", {
			effectiveDirective: "frame-src",
			disposition: "enforce",
			blockedURI: new URL(blockedAppSrc).origin,
			originalPolicy,
			sourceFile: location.href,
		}),
	);
}

function buildWorkspaceApp(
	overrides: Partial<WorkspaceAppWithAgent> = {},
): WorkspaceAppWithAgent {
	return {
		...MockWorkspaceApp,
		agent: MockWorkspaceAgent,
		health: "healthy",
		...overrides,
	};
}
