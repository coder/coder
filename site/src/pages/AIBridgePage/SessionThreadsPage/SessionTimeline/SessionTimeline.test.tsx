import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockAIBridgeThread, MockSession } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { SessionTimeline } from "./SessionTimeline";

describe("SessionTimeline", () => {
	it("exposes threads as an ordered list", () => {
		renderComponent(
			<SessionTimeline
				initiator={MockSession.initiator}
				threads={[
					{ ...MockAIBridgeThread, id: "thread-1" },
					{ ...MockAIBridgeThread, id: "thread-2" },
					{ ...MockAIBridgeThread, id: "thread-3" },
				]}
				networkCalls={[]}
				searchQuery=""
				hasNextPage={false}
				isFetchingNextPage={false}
				onFetchNextPage={vi.fn()}
			/>,
		);

		const threads = screen.getByRole("list", { name: "Threads" });
		expect(threads.tagName).toBe("OL");
		expect(within(threads).getAllByRole("listitem")).toHaveLength(3);
	});

	it("gives repeated tool calls distinct names and exposes their level and expanded state", async () => {
		const user = userEvent.setup();
		const [action] = MockAIBridgeThread.agentic_actions;
		const [toolCall] = action.tool_calls;
		const readFileAction = (id: string) => ({
			...action,
			tool_calls: [{ ...toolCall, id, tool: "read_file" }],
		});
		renderComponent(
			<SessionTimeline
				initiator={MockSession.initiator}
				threads={[
					{
						...MockAIBridgeThread,
						agentic_actions: [
							readFileAction("read-1"),
							readFileAction("read-2"),
						],
					},
				]}
				networkCalls={[]}
				searchQuery=""
				hasNextPage={false}
				isFetchingNextPage={false}
				onFetchNextPage={vi.fn()}
			/>,
		);

		const loopToggle = screen.getByRole("button", { name: /Agentic loop/ });
		expect(
			screen.getByRole("heading", { level: 3, name: /Agentic loop/ }),
		).toContainElement(loopToggle);
		expect(loopToggle).toHaveAttribute("aria-expanded", "false");
		await user.click(loopToggle);
		expect(loopToggle).toHaveAttribute("aria-expanded", "true");

		screen.getByRole("button", { name: "Tool call read_file 1" });
		const secondToggle = screen.getByRole("button", {
			name: "Tool call read_file 2",
		});
		expect(
			screen.getByRole("heading", { level: 4, name: "Tool call read_file 2" }),
		).toContainElement(secondToggle);
		expect(secondToggle).toHaveAttribute("aria-expanded", "false");
		await user.click(secondToggle);
		expect(secondToggle).toHaveAttribute("aria-expanded", "true");
		expect(
			document.getElementById(secondToggle.getAttribute("aria-controls") ?? ""),
		).toContainElement(screen.getByRole("region", { name: "read_file input" }));
	});

	it("lets keyboard users focus the tool call input to scroll it", async () => {
		const user = userEvent.setup();
		renderComponent(
			<SessionTimeline
				initiator={MockSession.initiator}
				threads={[MockAIBridgeThread]}
				networkCalls={[]}
				searchQuery=""
				hasNextPage={false}
				isFetchingNextPage={false}
				onFetchNextPage={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: /Agentic loop/ }));
		await user.click(screen.getByRole("button", { name: /Tool call/ }));
		await user.tab();
		await user.tab();
		expect(
			screen.getByRole("region", { name: "list_directory input" }),
		).toHaveFocus();
	});

	it("filters threads by matching tool call name and auto-expands the matching loop", () => {
		const [action] = MockAIBridgeThread.agentic_actions;
		const [toolCall] = action.tool_calls;
		const readFileThread = {
			...MockAIBridgeThread,
			id: "thread-2",
			prompt: "Refactor the authentication module",
			agentic_actions: [
				{
					...action,
					interception_id: "interception-2",
					tool_calls: [{ ...toolCall, id: "tool-2", tool: "read_file" }],
				},
			],
		};

		renderComponent(
			<SessionTimeline
				initiator={MockSession.initiator}
				threads={[MockAIBridgeThread, readFileThread]}
				networkCalls={[]}
				searchQuery="read_file"
				hasNextPage={false}
				isFetchingNextPage={false}
				onFetchNextPage={vi.fn()}
			/>,
		);

		const threads = screen.getByRole("list", { name: "Threads" });
		const items = within(threads).getAllByRole("listitem");
		expect(items).toHaveLength(1);
		expect(items[0]).toHaveTextContent("Refactor the authentication module");
		expect(screen.queryByText("Summarize the project structure")).toBeNull();
		expect(
			screen.getByRole("button", { name: /Agentic loop/ }),
		).toHaveAttribute("aria-expanded", "true");
		expect(
			screen.getByRole("button", { name: "Tool call read_file 1" }),
		).toHaveAttribute("aria-expanded", "true");
	});

	it("does not paginate via IntersectionObserver while a search query is active", () => {
		const observers: IntersectionObserverCallback[] = [];
		const originalObserver = globalThis.IntersectionObserver;

		class MockIntersectionObserver {
			constructor(callback: IntersectionObserverCallback) {
				observers.push(callback);
			}
			observe = vi.fn();
			disconnect = vi.fn();
			unobserve = vi.fn();
		}

		vi.stubGlobal("IntersectionObserver", MockIntersectionObserver);
		try {
			const onFetchNextPage = vi.fn();
			const { rerender } = renderComponent(
				<SessionTimeline
					initiator={MockSession.initiator}
					threads={[MockAIBridgeThread]}
					networkCalls={[]}
					searchQuery="no-such-event"
					hasNextPage
					isFetchingNextPage={false}
					onFetchNextPage={onFetchNextPage}
				/>,
			);

			expect(observers).toHaveLength(0);
			expect(onFetchNextPage).not.toHaveBeenCalled();

			rerender(
				<SessionTimeline
					initiator={MockSession.initiator}
					threads={[MockAIBridgeThread]}
					networkCalls={[]}
					searchQuery=""
					hasNextPage
					isFetchingNextPage={false}
					onFetchNextPage={onFetchNextPage}
				/>,
			);

			expect(observers).toHaveLength(1);
			act(() => {
				observers[0](
					[{ isIntersecting: true } as IntersectionObserverEntry],
					{} as IntersectionObserver,
				);
			});
			expect(onFetchNextPage).toHaveBeenCalledTimes(1);
		} finally {
			vi.stubGlobal("IntersectionObserver", originalObserver);
		}
	});
});
