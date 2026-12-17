import type { Meta, StoryObj } from "@storybook/react-vite";
import { MockUserOwner } from "#/testHelpers/entities";
import { withAuthProvider } from "#/testHelpers/storybook";
import { WorkspaceAppBlocked } from "./WorkspaceAppBlocked";

const meta: Meta<typeof WorkspaceAppBlocked> = {
	title: "modules/apps/WorkspaceAppBlocked",
	component: WorkspaceAppBlocked,
	decorators: [withAuthProvider],
	parameters: {
		layout: "fullscreen",
		user: MockUserOwner,
	},
	args: {
		reason: { kind: "missing-wildcard" },
	},
};

export default meta;
type Story = StoryObj<typeof meta>;

export const MissingWildcard: Story = {};

export const MissingWildcardAdmin: Story = {
	parameters: {
		permissions: {
			editDeploymentConfig: true,
		},
	},
};

export const ProxyPolicyAdmin: Story = {
	args: {
		reason: {
			kind: "csp",
			src: "https://code-server--main--workspace--alice.apps.example.com:8443/",
			origin:
				"https://code-server--main--workspace--alice.apps.example.com:8443",
			onlyByCoderPolicy: false,
		},
	},
	parameters: {
		permissions: {
			editDeploymentConfig: true,
		},
	},
};
