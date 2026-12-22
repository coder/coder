import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ProviderRow.stories";

const { NotSupportedInAgents, WithHostnameCollisionWarning } =
	composeStories(stories);

describe("ProviderRow", () => {
	it.each([
		{ Story: NotSupportedInAgents, name: "Not supported in Agents" },
		{
			Story: WithHostnameCollisionWarning,
			name: /^Warning:.*api\.openai\.com/,
		},
	])(
		"activating the $name badge does not open the provider",
		async ({ Story, name }) => {
			const user = userEvent.setup();
			const { router } = render(<Story link="/providers/openai" />);
			const badge = screen.getByRole("button", { name });

			await user.tab();
			await user.tab();
			expect(badge).toHaveFocus();
			await user.keyboard("{Enter} ");
			await user.click(badge);
			expect(router.state.location.pathname).toBe("/");

			await user.tab({ shift: true });
			await user.keyboard("{Enter}");
			expect(router.state.location.pathname).toBe("/providers/openai");
		},
	);
});
