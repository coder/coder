import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, Link, Outlet } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MockChatModel } from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockDefaultOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { UserCompactionThresholdSettings } from "./UserCompactionThresholdSettings";

const mockFirstModel = {
	...MockChatModel,
	organization_id: MockDefaultOrganization.id,
	display_name: "First model",
};
const mockSecondModel = {
	...mockFirstModel,
	id: "model-2",
	display_name: "Second model",
};

const setup = (
	props: Partial<
		React.ComponentProps<typeof UserCompactionThresholdSettings>
	> = {},
) => {
	vi.useFakeTimers();
	const onSaveThreshold = vi.fn(
		async (_id: string, _value: number) => undefined,
	);
	const onResetThreshold = vi.fn(async (_id: string) => undefined);
	const router = createMemoryRouter(
		[
			{
				element: (
					<>
						<Link to="/general">General settings</Link>
						<Outlet />
					</>
				),
				children: [
					{
						path: "/compaction",
						element: (
							<UserCompactionThresholdSettings
								models={[mockFirstModel, mockSecondModel]}
								providerInfoByID={new Map()}
								organizations={[MockDefaultOrganization]}
								compactionTriggersByOrganizationID={new Map()}
								compactionTriggerLoadErrors={[]}
								isLoadingModels={false}
								thresholds={[]}
								isThresholdsLoading={false}
								thresholdsError={undefined}
								onSaveThreshold={onSaveThreshold}
								onResetThreshold={onResetThreshold}
								{...props}
							/>
						),
					},
					{ path: "/general", element: <h1>General settings</h1> },
				],
			},
		],
		{ initialEntries: ["/compaction"] },
	);
	renderWithRouter(router);
	const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTimeAsync });
	const typeThreshold = async (name: RegExp, text: string) => {
		const input = screen.getByRole("textbox", { name });
		await user.clear(input);
		await user.type(input, text);
	};
	return { router, onSaveThreshold, onResetThreshold, user, typeThreshold };
};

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
	it("coalesces typed and keyboard slider changes until editing stops", async () => {
		const { user, typeThreshold, onSaveThreshold } = setup();
		await typeThreshold(/First model/, "89");
		await advance(1000);
		act(() => screen.getByRole("slider", { name: /First model/ }).focus());
		await user.keyboard("{ArrowRight}");
		await advance(1000);
		expect(onSaveThreshold).not.toHaveBeenCalled();
		await advance(500);
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith(
			mockFirstModel.id,
			90,
		);
		expect(unloadIsBlocked()).toBe(false);
	});

	it.each([65, 42])(
		"pauses a pending save while dragging and saves the released value of %i",
		async (value) => {
			vi.mocked(HTMLElement.prototype.hasPointerCapture).mockReturnValue(true);
			vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
				new DOMRect(0, 0, 100, 20),
			);
			const { user, typeThreshold, onSaveThreshold } = setup();
			await typeThreshold(/First model/, "65");
			const slider = screen.getByRole("slider", { name: /First model/ });
			await user.pointer([
				{ target: slider, keys: "[MouseLeft>]", coords: { x: 65 } },
				{ target: slider, coords: { x: value } },
			]);
			await advance(2000);
			expect(onSaveThreshold).not.toHaveBeenCalled();
			await user.pointer({ target: slider, keys: "[/MouseLeft]" });
			await advance();
			expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith(
				mockFirstModel.id,
				value,
			);
		},
	);

	it("does not submit an invalid number's prefix or a reverted edit", async () => {
		const { typeThreshold, onSaveThreshold, onResetThreshold } = setup();
		await typeThreshold(/First model/, "150{Enter}");
		await typeThreshold(/Second model/, "85");
		await typeThreshold(/Second model/, "70");
		await advance();
		expect(onSaveThreshold).not.toHaveBeenCalled();
		expect(onResetThreshold).not.toHaveBeenCalled();
		expect(unloadIsBlocked()).toBe(false);
	});

	it("resets an existing override without storing the default as a personal threshold", async () => {
		const { user, onResetThreshold, onSaveThreshold } = setup({
			thresholds: [
				{ model_config_id: mockFirstModel.id, threshold_percent: 90 },
			],
		});
		await user.click(screen.getByRole("button", { name: /Reset First model/ }));
		expect(document.activeElement).toBe(
			screen.getByRole("slider", { name: /First model/ }),
		);
		await advance();
		expect(onResetThreshold).toHaveBeenCalledExactlyOnceWith(mockFirstModel.id);
		expect(onSaveThreshold).not.toHaveBeenCalled();
	});

	it("saves pending edits across pages and resets the page when filtering", async () => {
		const { user, typeThreshold, onSaveThreshold, router } = setup({
			models: [
				...Array.from({ length: 10 }, (_, index) => ({
					...mockFirstModel,
					id: `model-a${index}`,
					display_name: `Alpha ${index}`,
					model: `alpha-${index}`,
				})),
				mockSecondModel,
			],
		});
		await typeThreshold(/Alpha 0/, "65");
		await user.click(screen.getByRole("button", { name: "Next page" }));
		await advance(0);
		expect(router.state.location.search).toBe("?page=2");
		await typeThreshold(/Second model/, "100");
		await user.type(
			screen.getByRole("combobox", { name: "Search and filter models…" }),
			"alpha",
		);
		await advance();
		expect(router.state.location.search).toBe("?filter=alpha");
		expect(onSaveThreshold).toHaveBeenCalledTimes(2);
		expect(onSaveThreshold).toHaveBeenCalledWith("model-a0", 65);
		expect(onSaveThreshold).toHaveBeenCalledWith(mockSecondModel.id, 100);
	});

	it("targets the selected provider and organization when model labels are identical", async () => {
		const mockTarget = {
			...mockFirstModel,
			id: "target",
			ai_provider_id: "custom",
		};
		const { user, typeThreshold, onSaveThreshold, router } = setup({
			models: [
				mockFirstModel,
				mockTarget,
				{ ...mockTarget, id: "other", organization_id: MockOrganization2.id },
			],
			organizations: [MockDefaultOrganization, MockOrganization2],
			providerInfoByID: new Map([
				[
					mockFirstModel.ai_provider_id,
					{ provider: "openai", displayName: "OpenAI", icon: "" },
				],
				[
					"custom",
					{ provider: "openai", displayName: "Internal AI", icon: "" },
				],
			]),
		});
		await user.type(
			screen.getByRole("combobox", { name: "Search and filter models…" }),
			"provider:",
		);
		await advance(300);
		await user.click(screen.getByRole("option", { name: "Internal AI" }));
		await advance(0);
		await typeThreshold(/First model/, "45");
		await advance(1499);
		expect(onSaveThreshold).not.toHaveBeenCalled();
		await advance(1);
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith(mockTarget.id, 45);

		await user.type(
			screen.getByRole("combobox", { name: "Search and filter models…" }),
			"provider:",
		);
		await advance(300);
		await user.click(screen.getByRole("option", { name: "OpenAI" }));
		await advance(0);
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
		await advance();
		expect(onSaveThreshold).toHaveBeenCalledWith(mockFirstModel.id, 50);
		expect(onSaveThreshold).toHaveBeenCalledWith(mockTarget.id, 60);
	});

	it("keeps failed changes available for retry even when the organization is filtered out", async () => {
		const pendingSave = createDeferred<unknown>();
		const onSaveThreshold = vi
			.fn()
			.mockReturnValueOnce(pendingSave.promise)
			.mockRejectedValueOnce(new Error("Network error"))
			.mockResolvedValue(undefined);
		const { user, typeThreshold, router } = setup({
			models: [
				mockFirstModel,
				{ ...mockSecondModel, organization_id: MockOrganization2.id },
			],
			organizations: [MockDefaultOrganization, MockOrganization2],
			thresholds: [
				{ model_config_id: mockSecondModel.id, threshold_percent: 15 },
			],
			onSaveThreshold,
		});
		await typeThreshold(/First model/, "0");
		await advance();
		await user.click(
			screen.getByRole("button", {
				name: `Remove organization:${MockDefaultOrganization.name}`,
			}),
		);
		await advance(0);
		await typeThreshold(/Second model/, "55");
		await advance();
		await typeThreshold(/Second model/, "150{Enter}");
		await user.type(
			screen.getByRole("combobox", { name: "Search and filter models…" }),
			"first",
		);
		await advance();
		expect(onSaveThreshold).toHaveBeenCalledTimes(2);
		expect(onSaveThreshold).toHaveBeenNthCalledWith(1, mockFirstModel.id, 0);
		await act(async () => pendingSave.resolve(undefined));
		expect(unloadIsBlocked()).toBe(true);
		await user.click(screen.getByRole("link", { name: "General settings" }));
		expect(router.state.location.pathname).toBe("/compaction");
		await user.click(screen.getByRole("button", { name: "Stay" }));
		await user.click(
			screen.getByRole("button", { name: /Retry saving Second model/ }),
		);
		await advance();
		expect(onSaveThreshold).toHaveBeenNthCalledWith(3, mockSecondModel.id, 55);
		expect(unloadIsBlocked()).toBe(false);
		await user.click(screen.getByRole("link", { name: "General settings" }));
		expect(router.state.location.pathname).toBe("/general");
	});
});
