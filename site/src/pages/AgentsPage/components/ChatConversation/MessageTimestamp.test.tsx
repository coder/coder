import { act, render, screen } from "@testing-library/react";
import { expect, it, onTestFinished, vi } from "vitest";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import { MessageClockProvider, MessageTimestamp } from "./MessageTimestamp";

const createdAt = "2026-03-10T00:00:00.000Z";
const minutesAfterCreation = (minutes: number) =>
	Date.parse(createdAt) + minutes * 60_000;

const relativeTime = () => screen.getByText(/^(now|\d+[mh])$/);

const useFakeClock = (now: number) => {
	vi.useFakeTimers();
	vi.setSystemTime(now);
	onTestFinished(() => {
		vi.useRealTimers();
	});
};

it("updates the relative time while the page stays open", () => {
	useFakeClock(minutesAfterCreation(0));
	render(
		<TooltipProvider>
			<MessageClockProvider>
				<MessageTimestamp createdAt={createdAt} alwaysVisible />
			</MessageClockProvider>
		</TooltipProvider>,
	);
	expect(relativeTime()).toHaveTextContent("now");

	act(() => {
		vi.advanceTimersByTime(2 * 60_000);
	});

	expect(relativeTime()).toHaveTextContent("2m");
});

it("keeps a pinned time below a provider that would otherwise tick", () => {
	useFakeClock(minutesAfterCreation(90));
	render(
		<TooltipProvider>
			<MessageClockProvider now={minutesAfterCreation(5)}>
				<MessageClockProvider>
					<MessageTimestamp createdAt={createdAt} alwaysVisible />
				</MessageClockProvider>
			</MessageClockProvider>
		</TooltipProvider>,
	);

	act(() => {
		vi.advanceTimersByTime(2 * 60_000);
	});

	expect(relativeTime()).toHaveTextContent("5m");
});
