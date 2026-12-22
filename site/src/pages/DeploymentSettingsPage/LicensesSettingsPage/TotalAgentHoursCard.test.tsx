import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockAgentRuntimeHoursFeature } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./TotalAgentHoursCard.stories";

const { Default } = composeStories(stories);

const focusHoursInfo = async () => {
	const user = userEvent.setup();
	const trigger = screen.getByRole("button", {
		name: "Total Agent Hours information",
	});
	await user.tab();
	expect(trigger).toHaveFocus();
	return trigger;
};

describe("TotalAgentHoursCard", () => {
	it("updates the focused warning from 99.9% to allocation and then the coincident hard cap", async () => {
		const mockNearAllocation = {
			...MockAgentRuntimeHoursFeature,
			soft_limit: 999,
			actual: 999,
			actual_ms: 999 * 3_600_000,
		};
		const { rerender } = renderComponent(
			<Default feature={mockNearAllocation} />,
		);
		const trigger = await focusHoursInfo();
		await waitFor(() =>
			expect(trigger).toHaveAccessibleDescription(/used 99\.9% or more/),
		);

		const mockAtAllocation = {
			...mockNearAllocation,
			actual: 1000,
			actual_ms: 1000 * 3_600_000,
		};
		rerender(<Default feature={mockAtAllocation} />);
		expect(trigger).toHaveAccessibleDescription(
			/used 100% .*license\. Contact sales/,
		);

		const mockAtHardCap = { ...mockAtAllocation, hard_limit: 1000 };
		rerender(<Default feature={mockAtHardCap} />);
		expect(trigger).toHaveAccessibleDescription(
			/reached the hard cap of 1,000 hours/,
		);
	});

	it("distinguishes missing usage from zero hours at a zero soft limit", async () => {
		const mockMissingUsage = {
			...MockAgentRuntimeHoursFeature,
			soft_limit: 0,
			actual: undefined,
			actual_ms: undefined,
		};
		const { rerender } = renderComponent(
			<Default feature={mockMissingUsage} />,
		);
		const trigger = await focusHoursInfo();
		await waitFor(() =>
			expect(trigger).toHaveAccessibleDescription(/warning appears at 0%/),
		);

		const mockZeroUsage = { ...mockMissingUsage, actual: 0, actual_ms: 0 };
		rerender(<Default feature={mockZeroUsage} />);
		expect(trigger).toHaveAccessibleDescription(/used 0% or more/);
	});

	it("reports the exact 29% threshold and fractional overage in the focused description", async () => {
		const mockBelowSoftLimit = {
			...MockAgentRuntimeHoursFeature,
			limit: 100,
			soft_limit: 29,
			actual: 10,
			actual_ms: 10 * 3_600_000,
		};
		const { rerender } = renderComponent(
			<Default feature={mockBelowSoftLimit} />,
		);
		const trigger = await focusHoursInfo();
		await waitFor(() =>
			expect(trigger).toHaveAccessibleDescription(/warning appears at 29%/),
		);

		const mockFractionalOverage = {
			...mockBelowSoftLimit,
			actual: 100,
			actual_ms: 100 * 3_600_000 + 6 * 60_000,
		};
		rerender(<Default feature={mockFractionalOverage} />);
		expect(trigger).toHaveAccessibleDescription(/used 100\.1%/);
	});
});
