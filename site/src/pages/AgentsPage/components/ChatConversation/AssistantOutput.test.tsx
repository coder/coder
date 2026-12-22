import { composeStory } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import { QueryClientProvider } from "react-query";
import { expect, it } from "vitest";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import meta, { RetryOverloaded } from "./AssistantOutput.stories";

it("links overloaded retries to the provider status page", () => {
	const Overloaded = composeStory(RetryOverloaded, meta);
	render(
		<QueryClientProvider client={createTestQueryClient()}>
			<Overloaded />
		</QueryClientProvider>,
	);

	expect(screen.getByRole("link", { name: /^Status\b/ })).toHaveAttribute(
		"href",
		"https://status.anthropic.com",
	);
});
