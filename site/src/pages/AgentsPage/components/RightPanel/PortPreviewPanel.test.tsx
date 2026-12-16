import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { MockWorkspace, MockWorkspaceAgent } from "#/testHelpers/entities";
import type { UserRightPanelTab } from "../../utils/rightPanelTabs";
import { PortPreviewPanel } from "./PortPreviewPanel";
import * as stories from "./PortPreviewPanel.stories";

const { InvalidWildcardHost } = composeStories(stories);

const previewTab: Extract<UserRightPanelTab, { kind: "port" }> = {
	id: "port-3000",
	kind: "port",
	label: "Preview :3000",
	agentId: MockWorkspaceAgent.id,
	port: 3000,
	protocol: "http",
};

describe("PortPreviewPanel", () => {
	it("frames the port-forwarded URL and links to it in a new tab when ready", () => {
		render(
			<PortPreviewPanel
				workspace={MockWorkspace}
				agent={MockWorkspaceAgent}
				host="*.apps.example.com"
				tab={previewTab}
			/>,
		);

		const expectedUrl = new URL(
			`${window.location.protocol}//3000--${MockWorkspaceAgent.name}--${MockWorkspace.name}--${MockWorkspace.owner_name}.apps.example.com/`,
		).toString();
		const openLink = screen.getByRole("link", { name: "Open port in new tab" });
		expect(openLink).toHaveAttribute("href", expectedUrl);
		expect(screen.getByTitle("Preview :3000")).toHaveAttribute(
			"src",
			expectedUrl,
		);
	});

	it("disables the external link and omits the iframe when the wildcard host produces an invalid URL", () => {
		render(<InvalidWildcardHost />);

		expect(
			screen.getByRole("button", { name: "Open port in new tab" }),
		).toBeDisabled();
		expect(screen.queryByTitle("Preview :3000")).toBeNull();
	});
});
