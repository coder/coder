import { act, render, screen } from "@testing-library/react";
import { MockResizeObserver } from "#/testHelpers/resizeObserver";
import { ActiveUserChart } from "./ActiveUserChart";

afterEach(() => {
	vi.unstubAllGlobals();
});

it("exposes active users as a named chart without application mode", async () => {
	MockResizeObserver.reset();
	vi.stubGlobal("ResizeObserver", MockResizeObserver);
	render(<ActiveUserChart data={[{ date: "2024-01-01", amount: 12 }]} />);

	await act(() => MockResizeObserver.getLast().simulateResize(500, 300));

	const chart = screen.getByRole("group", { name: "Active users" });
	expect(chart).toHaveAttribute("aria-roledescription", "chart");
});
