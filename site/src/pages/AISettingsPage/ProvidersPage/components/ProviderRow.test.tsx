import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ProviderRow.stories";

const { NotSupportedInAgents, WithHostnameCollisionWarning } =
	composeStories(stories);

describe("ProviderRow", () => {
	it("does not trigger row click when activating the Agents unsupported badge", async () => {
		const user = userEvent.setup();
		const onClick = vi.fn();
		render(<NotSupportedInAgents onClick={onClick} />);
		const badge = screen.getByRole("button", {
			name: "Not supported in Agents",
		});

		await user.hover(badge);
		badge.focus();
		await user.keyboard("{Enter}");
		await user.keyboard(" ");
		await user.click(badge);

		expect(onClick).not.toHaveBeenCalled();
	});

	it("exposes the warning text in the badge accessible name and does not trigger row click", async () => {
		const user = userEvent.setup();
		const onClick = vi.fn();
		render(<WithHostnameCollisionWarning onClick={onClick} />);
		const badge = screen.getByRole("button", { name: /^Warning:/ });

		expect(badge).toHaveAccessibleName(
			expect.stringContaining("api.openai.com"),
		);

		await user.hover(badge);
		badge.focus();
		await user.keyboard("{Enter}");
		await user.keyboard(" ");
		await user.click(badge);

		expect(onClick).not.toHaveBeenCalled();
	});
});
