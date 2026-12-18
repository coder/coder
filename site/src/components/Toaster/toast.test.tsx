import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Dialog, DialogContent, DialogTitle } from "#/components/Dialog/Dialog";
import { Toaster } from "./Toaster";
import { toast } from "./toast";

const SONNER_DEFAULT_DURATION_MS = 4_000;

describe("toast", () => {
	beforeEach(() => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		render(<Toaster />);
	});

	afterEach(() => {
		toast.dismiss();
		vi.useRealTimers();
	});

	it("keeps error toasts visible until the user dismisses them", async () => {
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		toast.error('Failed to open "Cursor Desktop".', {
			description: "The app must be installed first.",
		});
		expect(
			await screen.findByText('Failed to open "Cursor Desktop".'),
		).toBeInTheDocument();

		await vi.advanceTimersByTimeAsync(SONNER_DEFAULT_DURATION_MS * 10);
		expect(
			screen.getByText('Failed to open "Cursor Desktop".'),
		).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Close toast" }));
		await vi.advanceTimersByTimeAsync(1_000);
		await waitFor(() =>
			expect(
				screen.queryByText('Failed to open "Cursor Desktop".'),
			).not.toBeInTheDocument(),
		);
	});

	it("keeps the error toast of a rejected promise visible", async () => {
		toast.promise(Promise.reject(new Error("already a member")), {
			loading: "Adding member...",
			error: (err) => ({
				message: "Failed to add member.",
				description: err instanceof Error ? err.message : undefined,
			}),
		});
		expect(
			await screen.findByText("Failed to add member."),
		).toBeInTheDocument();

		await vi.advanceTimersByTimeAsync(SONNER_DEFAULT_DURATION_MS * 10);
		expect(screen.getByText("Failed to add member.")).toBeInTheDocument();
		expect(screen.getByText("already a member")).toBeInTheDocument();
	});

	it.each([
		["success", "Success"],
		["info", "Info"],
		["warning", "Warning"],
		["error", "Error"],
	] as const)("announces the %s severity", async (type, label) => {
		toast[type]("Member added.");

		expect(await screen.findByRole("listitem")).toHaveTextContent(
			`${label}: Member added.`,
		);
	});

	it("names the notifications region only while toasts are shown", async () => {
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		expect(
			screen.queryByRole("region", { name: /Notifications/ }),
		).not.toBeInTheDocument();

		toast.success("Member added.");
		expect(
			await screen.findByRole("region", { name: /Notifications/ }),
		).toHaveTextContent("Member added.");

		await user.click(screen.getByRole("button", { name: "Close toast" }));
		await waitFor(() =>
			expect(
				screen.queryByRole("region", { name: /Notifications/ }),
			).not.toBeInTheDocument(),
		);
	});

	it.each([
		["toast", toast],
		["toast.message", toast.message],
		["toast.success", toast.success],
		["toast.info", toast.info],
		["toast.warning", toast.warning],
	] as const)(
		"%s keeps a toast with an action until the user acts on it",
		async (_name, show) => {
			const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
			const onClick = vi.fn();
			show("Chat moved.", { action: { label: "Pin project", onClick } });
			await screen.findByText("Chat moved.");

			await vi.advanceTimersByTimeAsync(SONNER_DEFAULT_DURATION_MS * 10);
			await user.click(screen.getByRole("button", { name: "Pin project" }));

			expect(onClick).toHaveBeenCalledOnce();
		},
	);

	it("dismisses a toast over an open dialog without closing the dialog", async () => {
		// Modal dialogs set pointer-events: none on the body, and jsdom does not
		// apply the toast's Tailwind override.
		const user = userEvent.setup({
			advanceTimers: vi.advanceTimersByTime,
			pointerEventsCheck: 0,
		});
		const onOpenChange = vi.fn();
		render(
			<Dialog defaultOpen onOpenChange={onOpenChange}>
				<DialogContent>
					<DialogTitle>Add users</DialogTitle>
				</DialogContent>
			</Dialog>,
		);
		toast.error("Cannot add the same user to a group twice!");

		await user.click(
			await screen.findByRole("button", { name: "Close toast" }),
		);
		await waitFor(() =>
			expect(
				screen.queryByRole("button", { name: "Close toast" }),
			).not.toBeInTheDocument(),
		);
		expect(onOpenChange).not.toHaveBeenCalled();
	});

	it("still auto-dismisses success toasts", async () => {
		toast.success("Member added.");
		expect(await screen.findByText("Member added.")).toBeInTheDocument();

		await vi.advanceTimersByTimeAsync(SONNER_DEFAULT_DURATION_MS * 2);
		await waitFor(() =>
			expect(screen.queryByText("Member added.")).not.toBeInTheDocument(),
		);
	});
});
