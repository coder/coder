import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatStatus } from "#/api/typesGenerated";
import { useChatStatusIndicator } from "./useChatStatusIndicator";

const renderIndicator = (status: ChatStatus) =>
	renderHook(
		({ status }: { status: ChatStatus }) =>
			useChatStatusIndicator(status, true, false),
		{ initialProps: { status } },
	);

describe("useChatStatusIndicator", () => {
	beforeEach(() => {
		vi.useFakeTimers();
	});
	afterEach(() => {
		vi.useRealTimers();
	});

	it("keeps showing Working after a run ends, then shows the unread dot", () => {
		const { result, rerender } = renderIndicator("running");
		expect(result.current).toMatchObject({ label: "Working", isUnread: false });

		rerender({ status: "waiting" });
		expect(result.current).toMatchObject({ label: "Working", isUnread: false });

		act(() => {
			vi.advanceTimersByTime(1500);
		});
		expect(result.current).toMatchObject({
			label: "Idle",
			isUnread: true,
			showUnreadDotAsStatus: true,
		});
	});

	it("goes straight to Idle after a stop", () => {
		const { result, rerender } = renderIndicator("running");
		rerender({ status: "interrupting" });
		expect(result.current).toMatchObject({
			label: "Interrupting",
			isUnread: false,
		});

		rerender({ status: "waiting" });
		expect(result.current).toMatchObject({
			label: "Idle",
			isUnread: true,
			showUnreadDotAsStatus: true,
		});
	});

	it("keeps an unread error icon and puts the dot on the right", () => {
		const { result } = renderIndicator("error");
		expect(result.current).toMatchObject({
			label: "Error",
			isUnread: true,
			showUnreadDotAsStatus: false,
			showTrailingUnreadDot: true,
		});
	});
});
