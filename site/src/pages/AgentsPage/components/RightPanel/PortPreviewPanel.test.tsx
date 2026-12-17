import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { MockWorkspace, MockWorkspaceAgent } from "#/testHelpers/entities";
import * as stories from "./PortPreviewPanel.stories";

const { AgentDisconnected, InvalidWildcardHost, MissingWildcardHost } =
	composeStories(stories);

describe("PortPreviewPanel", () => {
	it.each([
		{ reason: "the wildcard host is missing", Story: MissingWildcardHost },
		{ reason: "the agent is disconnected", Story: AgentDisconnected },
	])("disables opening the preview when $reason", ({ Story }) => {
		render(<Story />);
		expect(
			screen.getByRole("button", { name: "Open port in new tab" }),
		).toBeDisabled();
	});

	it("only enables keyboard navigation to the forwarded preview once the wildcard host is valid", async () => {
		const user = userEvent.setup();
		const { rerender } = render(<InvalidWildcardHost />);
		await user.tab();
		expect(document.body).toHaveFocus();

		rerender(<InvalidWildcardHost host="*.apps.example.com" />);
		await user.tab();
		const openLink = screen.getByRole("link", { name: "Open port in new tab" });
		expect(openLink).toHaveFocus();
		const expectedUrl = new URL(
			`${window.location.protocol}//3000--${MockWorkspaceAgent.name}--${MockWorkspace.name}--${MockWorkspace.owner_name}.apps.example.com/`,
		).toString();
		expect(openLink).toHaveAttribute("href", expectedUrl);
		expect(openLink).toHaveAttribute("target", "_blank");
		expect(screen.getByTitle("Preview :3000")).toHaveAttribute(
			"src",
			expectedUrl,
		);
	});
});
