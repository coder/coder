import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import type { Feature } from "#/api/typesGenerated";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./TotalAgentHoursCard.stories";

const {
	ReachedAllocation,
	Default,
	ReachedSoftLimit,
	MissingActual,
	ReachedHardCap,
} = composeStories(stories);

const renderWithUsage = (
	Story: typeof Default,
	overrides: Partial<Feature>,
) => {
	const { feature } = Story.args;
	if (!feature) {
		throw new Error(`${Story.storyName} requires an agent hours feature`);
	}
	render(<Story feature={{ ...feature, ...overrides }} />);
};

const openInfoTooltip = async (user: UserEvent) => {
	await user.hover(
		screen.getByRole("button", { name: "Total Agent Hours information" }),
	);
	return screen.findByRole("tooltip");
};

describe("TotalAgentHoursCard", () => {
	it("treats fractional tenths over allocation as reached allocation", async () => {
		const user = userEvent.setup();
		renderWithUsage(ReachedAllocation, {
			actual_ms: 1000 * 3_600_000 + 6 * 60_000,
		});

		expect(screen.getByText("1,000.1")).toHaveTextContent("1,000.1");
		const tooltip = await openInfoTooltip(user);
		expect(tooltip).toHaveTextContent(
			/You've used 100% of your total Agent Hours for this license\. Contact sales to receive more Agent Hours\./,
		);
	});

	it("formats exact integer soft-limit ratios without binary underflow", async () => {
		const user = userEvent.setup();
		renderWithUsage(Default, {
			limit: 100,
			soft_limit: 29,
			actual: 10,
			actual_ms: 10 * 3_600_000,
		});

		const tooltip = await openInfoTooltip(user);
		expect(tooltip).toHaveTextContent(
			/Total time agents have been working across all workspaces this license\. A soft-limit warning appears at 29%/,
		);
	});

	it("floors 99.9% soft-limit usage instead of rounding to 100%", async () => {
		const user = userEvent.setup();
		renderWithUsage(ReachedSoftLimit, {
			soft_limit: 999,
			actual: 999,
			actual_ms: 999 * 3_600_000,
		});

		const tooltip = await openInfoTooltip(user);
		expect(tooltip).toHaveTextContent(
			/You've used 99\.9% or more of your total Agent Hours for this license\. Agent sessions are still working normally, but you'll want to plan for the 100% limit\./,
		);
	});

	it("does not trigger a zero soft limit when actual usage is missing", async () => {
		const user = userEvent.setup();
		renderWithUsage(MissingActual, { soft_limit: 0 });

		expect(screen.getByText("N/A")).toHaveTextContent("N/A");
		const tooltip = await openInfoTooltip(user);
		expect(tooltip).toHaveTextContent(
			/^Total time agents have been working across all workspaces this license\. A soft-limit warning appears at 0%$/,
		);
	});

	it("triggers hard-cap state when hard_limit equals allocation and actual usage", async () => {
		const user = userEvent.setup();
		renderWithUsage(ReachedHardCap, {
			hard_limit: 1000,
			actual: 1000,
			actual_ms: 1000 * 3_600_000,
		});

		expect(
			screen.getByText(
				"Agent Hours limit reached. Concurrent chats are now limited to 5.",
			),
		).toHaveAttribute(
			"title",
			"Agent Hours limit reached. Concurrent chats are now limited to 5.",
		);
		const tooltip = await openInfoTooltip(user);
		expect(tooltip).toHaveTextContent(
			/You've used 100% of your total Agent Hours for this license and reached the hard cap of 1,000 hours\. Contact sales to receive more Agent Hours\./,
		);
	});
});
