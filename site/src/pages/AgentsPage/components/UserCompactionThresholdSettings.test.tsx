import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, Link } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { toast } from "#/components/Toaster/toast";
import {
	MockChatModel,
	MockChatModelProviderDescriptor,
	MockCompactionOrganization,
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import { MockOrganization2 } from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { catalogFor } from "./compactionFixtures";
import { UserCompactionThresholdSettings } from "./UserCompactionThresholdSettings";

const mockFirstModel = {
	...MockChatModel,
	display_name: "First model",
};
const mockSecondModel = {
	...mockFirstModel,
	id: "model-2",
	display_name: "Second model",
};

const setup = ({
	catalog = catalogFor([mockFirstModel, mockSecondModel]),
	thresholds = new Map<string, number>(),
	isLoading = false,
} = {}) => {
	vi.useFakeTimers();
	const onSaveThreshold = vi.fn(
		async (_id: string, _value: number | null) => undefined,
	);
	const router = createMemoryRouter(
		[
			{
				path: "/compaction",
				element: (
					<>
						<Link to="/general">General settings</Link>
						<UserCompactionThresholdSettings
							catalog={catalog}
							isLoading={isLoading}
							thresholds={thresholds}
							onSaveThreshold={onSaveThreshold}
						/>
					</>
				),
			},
			{ path: "/general", element: <h1>General settings</h1> },
		],
		{ initialEntries: ["/general", "/compaction"] },
	);
	const view = renderWithRouter(router);
	const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTimeAsync });
	const typeThreshold = async (name: RegExp, text: string) => {
		const input = screen.getByRole("textbox", { name });
		await user.clear(input);
		await user.type(input, text);
	};
	return { ...view, onSaveThreshold, user, typeThreshold };
};

const modelSearch = () =>
	screen.getByRole("combobox", { name: "Search and filter models…" });

const advance = async (ms = 1500) => {
	await act(async () => {
		await vi.advanceTimersByTimeAsync(ms);
	});
};
const unloadIsBlocked = () => {
	const event = new Event("beforeunload", { cancelable: true });
	window.dispatchEvent(event);
	return event.defaultPrevented;
};

afterEach(() => {
	vi.restoreAllMocks();
	vi.useRealTimers();
});

describe("UserCompactionThresholdSettings", () => {
	it("saves once when the debounce expires as the settings unmount", async () => {
		const { unmount, typeThreshold, onSaveThreshold } = setup();
		await typeThreshold(/First model/, "89");
		await advance(1000);
		await typeThreshold(/First model/, "90");
		await advance(1000);
		expect(onSaveThreshold).not.toHaveBeenCalled();
		act(() => {
			vi.advanceTimersByTime(500);
			expect(onSaveThreshold).toHaveBeenCalledOnce();
			unmount();
		});
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith(
			mockFirstModel.id,
			90,
		);
		expect(unloadIsBlocked()).toBe(false);
	});

	it.each([
		{ x: 65, end: "unchanged", saves: [[mockFirstModel.id, 65]] },
		{ x: 42, end: "release", saves: [[mockFirstModel.id, 42]] },
		{ x: 52, end: "release while loading", saves: [[mockFirstModel.id, 52]] },
		{ start: 1, x: 70, end: "release", saves: [] },
		{ x: 42, end: "filter", saves: [[mockFirstModel.id, 65]] },
		{ x: 42, end: "leave", saves: [[mockFirstModel.id, 65]] },
		{ x: 65, end: "reset", saves: [[mockSecondModel.id, 71]] },
	])(
		"saves only the committed value when dragging to $x: $end",
		async ({ start = 65, x, end, saves }) => {
			vi.mocked(HTMLElement.prototype.hasPointerCapture).mockReturnValue(true);
			vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
				new DOMRect(0, 0, 100, 20),
			);
			const { user, router, typeThreshold, onSaveThreshold } = setup({
				isLoading: end === "release while loading",
			});
			await typeThreshold(/First model/, String(start));
			const slider = screen.getByRole("slider", { name: /First model/ });
			await user.pointer([
				{ target: slider, keys: "[MouseLeft>]", coords: { x: start } },
				{ target: slider, coords: { x } },
			]);
			await advance(2000);
			expect(onSaveThreshold).not.toHaveBeenCalled();
			if (end === "reset") {
				const reset = screen.getByRole("button", { name: /Reset First model/ });
				act(() => reset.focus());
				await user.keyboard("{Enter}");
				const second = screen.getByRole("slider", { name: /Second model/ });
				act(() => second.focus());
				await user.keyboard("{ArrowRight}");
			}
			if (end === "leave") {
				await act(() => router.navigate(-1));
				expect(router.state.location.pathname).toBe("/general");
			} else if (end === "filter") {
				await act(() => router.navigate("?filter=second"));
			} else {
				await user.pointer({ target: slider, keys: "[/MouseLeft]" });
			}
			if (end !== "unchanged")
				expect(onSaveThreshold.mock.calls).toEqual(saves);
			await advance();
			expect(onSaveThreshold.mock.calls).toEqual(saves);
		},
	);

	it("does not submit an invalid number's prefix or a reverted edit", async () => {
		const { typeThreshold, onSaveThreshold } = setup();
		await typeThreshold(/First model/, "150{Enter}");
		await typeThreshold(/Second model/, "85");
		await typeThreshold(/Second model/, "70");
		await advance();
		expect(onSaveThreshold).not.toHaveBeenCalled();
		expect(unloadIsBlocked()).toBe(false);
	});

	it("saves keyboard steps and Enter immediately, ignoring later invalid input", async () => {
		const { user, typeThreshold, onSaveThreshold } = setup({
			thresholds: new Map([[mockFirstModel.id, 15]]),
		});
		await user.click(screen.getByRole("slider", { name: /First model/ }));
		await user.keyboard("{ArrowRight}");
		expect(onSaveThreshold).toHaveBeenCalledWith(mockFirstModel.id, 16);
		await typeThreshold(/First model/, "64{Tab}");
		await typeThreshold(/First model/, "150{Tab}");
		expect(onSaveThreshold).toHaveBeenCalledWith(mockFirstModel.id, 64);
		await typeThreshold(/Second model/, "65{Enter}");
		expect(onSaveThreshold).toHaveBeenCalledWith(mockSecondModel.id, 65);
		await typeThreshold(/Second model/, "150{Enter}");
		await advance();
		expect(onSaveThreshold).toHaveBeenCalledTimes(3);
	});

	it("resets immediately without storing the default percentage", async () => {
		const { user, typeThreshold, onSaveThreshold } = setup({
			thresholds: new Map([[mockFirstModel.id, 90]]),
		});
		await user.click(screen.getByRole("button", { name: /Reset First model/ }));
		expect(onSaveThreshold).toHaveBeenCalledWith(mockFirstModel.id, null);
		expect(document.activeElement).toBe(
			screen.getByRole("slider", { name: /First model/ }),
		);
		await typeThreshold(/First model/, "150{Enter}");
		await advance();
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith(
			mockFirstModel.id,
			null,
		);
	});

	it("saves pending edits across pages and resets the page when filtering", async () => {
		const mockAlphaModels = Array.from({ length: 11 }, (_, index) => ({
			...mockFirstModel,
			id: `model-a${index}`,
			display_name: `Alpha ${index}`,
			model: `alpha-0${index}`,
		}));
		const { user, typeThreshold, onSaveThreshold, router } = setup({
			catalog: catalogFor([...mockAlphaModels, mockSecondModel]),
		});
		const pendingSave = createDeferred<undefined>();
		onSaveThreshold.mockReturnValueOnce(pendingSave.promise);

		await typeThreshold(/Alpha 0/, "65");
		await user.click(screen.getByRole("button", { name: "Next page" }));
		await advance(0);
		expect(router.state.location.search).toBe("?page=2");
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith("model-a0", 65);
		await typeThreshold(/Second model/, "100");
		await user.type(modelSearch(), "alpha");
		await advance();
		expect(router.state.location.search).toBe("?filter=alpha");
		expect(onSaveThreshold).toHaveBeenCalledTimes(2);
		expect(onSaveThreshold).toHaveBeenCalledWith(mockSecondModel.id, 100);

		await user.type(modelSearch(), " 0");
		await advance(300);
		await user.click(screen.getByRole("button", { name: "Next page" }));
		await advance(300);
		expect(router.state.location.search).toBe("?filter=alpha+0&page=2");
		expect(router.state.historyAction).toBe("REPLACE");
		await act(async () => pendingSave.resolve(undefined));
		expect(unloadIsBlocked()).toBe(false);
		expect(router.state.location.pathname).toBe("/compaction");
	});

	it("targets the selected provider and organization when model labels are identical", async () => {
		const mockTarget = {
			...mockFirstModel,
			id: "target",
			ai_provider_id: "custom",
		};
		const mockOtherOrgModel = {
			...mockTarget,
			id: "other",
			organization_id: MockOrganization2.id,
		};
		const catalog = catalogFor(
			[mockFirstModel, mockTarget, mockOtherOrgModel],
			{
				organizations: [MockCompactionOrganization, MockOrganization2],
				providers: [
					MockChatModelProviderDescriptor,
					{
						...MockChatModelProviderDescriptor,
						id: "custom",
						display_name: "Internal AI",
					},
				],
			},
		);
		const { user, typeThreshold, onSaveThreshold, router } = setup({ catalog });
		const selectProvider = async (name: string) => {
			await user.type(modelSearch(), "provider:");
			await advance(300);
			await user.click(screen.getByRole("option", { name }));
			await advance(0);
		};

		await selectProvider("Internal AI");
		await typeThreshold(/First model/, "45");
		await advance(1499);
		expect(onSaveThreshold).not.toHaveBeenCalled();
		await advance(1);
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith(mockTarget.id, 45);

		await selectProvider("OpenAI");
		const filter = new URLSearchParams(router.state.location.search).get(
			"filter",
		);
		expect(filter?.split(" ")).toEqual(
			expect.arrayContaining([
				`provider:${mockTarget.ai_provider_id}`,
				`provider:${mockFirstModel.ai_provider_id}`,
			]),
		);
		await typeThreshold(/First model.*OpenAI/, "50");
		await typeThreshold(/First model.*Internal AI/, "60");
		expect(onSaveThreshold).toHaveBeenNthCalledWith(2, mockFirstModel.id, 50);
		expect(onSaveThreshold).toHaveBeenCalledTimes(2);
		await advance();
		expect(onSaveThreshold).toHaveBeenNthCalledWith(3, mockTarget.id, 60);
	});

	it("saves typed input on Back without waiting and reports a late failure", async () => {
		const { router, typeThreshold, onSaveThreshold } = setup();
		const notify = vi.spyOn(toast, "error");
		const pending = createDeferred<undefined>();
		onSaveThreshold.mockReturnValueOnce(pending.promise);
		await typeThreshold(/First model/, "55");
		await advance();
		await typeThreshold(/Second model/, "60");

		await act(() => router.navigate(-1));
		expect(router.state.location.pathname).toBe("/general");
		expect(router.state.historyAction).toBe("POP");
		expect(onSaveThreshold).toHaveBeenNthCalledWith(2, mockSecondModel.id, 60);
		await act(async () => pending.reject(new Error("Network error")));
		expect(notify).toHaveBeenCalledWith(
			expect.stringContaining("First model"),
			{
				description: "Network error",
			},
		);
		await advance();
		expect(onSaveThreshold).toHaveBeenCalledTimes(2);
	});

	it("discards a failed change without retrying or blocking navigation", async () => {
		const { user, typeThreshold, onSaveThreshold, router } = setup();
		onSaveThreshold.mockRejectedValueOnce(new Error("Network error"));
		await typeThreshold(/First model/, "55");
		await advance();
		await user.click(
			screen.getByRole("button", { name: /Discard changes for First model/ }),
		);
		await advance();
		expect(onSaveThreshold).toHaveBeenCalledTimes(1);
		await user.click(screen.getByRole("link", { name: "General settings" }));
		expect(router.state.location.pathname).toBe("/general");
	});

	it("keeps failed changes available for retry even when the organization is filtered out", async () => {
		const pendingSave = createDeferred<undefined>();
		const { user, typeThreshold, router, onSaveThreshold } = setup({
			catalog: catalogFor(
				[
					mockFirstModel,
					{ ...mockSecondModel, organization_id: MockOrganization2.id },
				],
				{ organizations: [MockCompactionOrganization, MockOrganization2] },
			),
			thresholds: new Map([[mockSecondModel.id, 15]]),
		});
		onSaveThreshold
			.mockReturnValueOnce(pendingSave.promise)
			.mockRejectedValueOnce(new Error("Network error"));
		await typeThreshold(/First model/, "0");
		await advance();
		await user.click(
			screen.getByRole("button", {
				name: `Remove organization:${MockCompactionOrganization.name}`,
			}),
		);
		await advance(0);
		await typeThreshold(/Second model/, "55");
		await advance();
		expect(onSaveThreshold).toHaveBeenCalledTimes(2);
		await typeThreshold(/Second model/, "150{Enter}");
		const search = modelSearch();
		await user.type(search, "first");
		await advance();
		expect(onSaveThreshold).toHaveBeenNthCalledWith(1, mockFirstModel.id, 0);
		await user.click(screen.getByRole("slider", { name: /First model/ }));
		expect(document.activeElement).toBe(search);
		await act(async () => pendingSave.resolve(undefined));
		expect(unloadIsBlocked()).toBe(true);
		const retry = screen.getByRole("button", {
			name: /Retry saving Second model/,
		});
		act(() => retry.focus());
		await user.keyboard("{Enter}");
		expect(document.activeElement).toBe(
			screen.getByRole("region", { name: "Model settings" }),
		);
		expect(onSaveThreshold).toHaveBeenNthCalledWith(3, mockSecondModel.id, 55);
		expect(unloadIsBlocked()).toBe(false);
		expect(router.state.location.pathname).toBe("/compaction");
	});
});
