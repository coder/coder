import { act, render, screen } from "@testing-library/react";
import { expect, it, onTestFinished, vi } from "vitest";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import { MessageClockProvider, MessageTimestamp } from "./MessageTimestamp";

it("updates the relative time while the page stays open", () => {
	const createdAt = "2026-03-10T00:00:00.000Z";
	vi.useFakeTimers();
	vi.setSystemTime(new Date(createdAt));
	onTestFinished(() => {
		vi.useRealTimers();
	});
	render(
		<TooltipProvider>
			<MessageClockProvider>
				<MessageTimestamp createdAt={createdAt} alwaysVisible />
			</MessageClockProvider>
		</TooltipProvider>,
	);
	const time = screen.getByRole("button");
	expect(time).toHaveTextContent("now");

	act(() => {
		vi.advanceTimersByTime(2 * 60_000);
	});

	expect(time).toHaveTextContent("2m");
});
