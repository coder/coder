import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, Link, Outlet } from "react-router";
import { describe, expect, it, vi } from "vitest";
import {
	MockChatModel,
	MockCompactionOrganization,
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import { MockOrganization2 } from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { catalogFor } from "./compactionFixtures";
import { UserCompactionThresholdSettings } from "./UserCompactionThresholdSettings";

const mockModels = [
	{
		...MockChatModel,
		id: "model-1",
		display_name: "First model",
	},
	{
		...MockChatModel,
		id: "model-2",
		display_name: "Second model",
	},
];

const setup = (
	props: Partial<
		React.ComponentProps<typeof UserCompactionThresholdSettings>
	> = {},
) => {
	const onSaveThreshold = vi.fn(async () => undefined);
	const onResetThreshold = vi.fn(async () => undefined);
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
								{...catalogFor(mockModels)}
								isLoadingModels={false}
								isThresholdsLoading={false}
								thresholdsError={undefined}
								thresholds={[]}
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
	return { router, onSaveThreshold, onResetThreshold, user: userEvent.setup() };
};

const rowFor = (name: string) =>
	within(screen.getByRole("row", { name: new RegExp(name) }));

const unloadIsBlocked = () => {
	const event = new Event("beforeunload", { cancelable: true });
	window.dispatchEvent(event);
	return event.defaultPrevented;
};

describe("UserCompactionThresholdSettings", () => {
	it("saves only the submitted row, prevents duplicate saves, and retains failed drafts for retry", async () => {
		const pendingSave = createDeferred<unknown>();
		const onSaveThreshold = vi
			.fn()
			.mockReturnValueOnce(pendingSave.promise)
			.mockRejectedValueOnce(new Error("Network error"))
			.mockResolvedValue(undefined);
		const { user, router } = setup({ onSaveThreshold });
		const first = rowFor("First model");
		const second = rowFor("Second model");
		await user.type(first.getByRole("textbox"), "90");
		await user.type(second.getByRole("textbox"), "55");
		await user.click(first.getByRole("button", { name: /^Save/ }));
		expect(document.activeElement).toBe(first.getByRole("textbox"));
		await user.click(first.getByRole("button", { name: /^Save/ }));
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith("model-1", 90);
		expect(unloadIsBlocked()).toBe(true);

		await user.click(second.getByRole("button", { name: /^Save/ }));
		expect(onSaveThreshold).toHaveBeenNthCalledWith(2, "model-2", 55);
		await act(async () => pendingSave.resolve(undefined));
		expect(document.activeElement).toBe(second.getByRole("textbox"));
		await user.click(second.getByRole("button", { name: /^Save/ }));
		expect(onSaveThreshold).toHaveBeenNthCalledWith(3, "model-2", 55);
		await waitFor(() => expect(unloadIsBlocked()).toBe(false));
		await user.click(screen.getByRole("link", { name: "General settings" }));
		expect(router.state.location.pathname).toBe("/general");
	});

	it("targets the right model when cancelling and submitting drafts with identical display names", async () => {
		const { user, onSaveThreshold } = setup({
			...catalogFor([
				{ ...mockModels[0], display_name: "Assistant", model: "chat-east" },
				{ ...mockModels[1], display_name: "Assistant", model: "chat-west" },
			]),
		});
		const first = rowFor("chat-east");
		const second = rowFor("chat-west");
		await user.type(first.getByRole("textbox"), "90");
		await user.type(second.getByRole("textbox"), "55");
		await user.click(first.getByRole("button", { name: /^Cancel/ }));
		expect(document.activeElement).toBe(first.getByRole("textbox"));
		expect(unloadIsBlocked()).toBe(true);
		await user.type(second.getByRole("textbox"), "{Enter}");
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith("model-2", 55);
		await waitFor(() => expect(unloadIsBlocked()).toBe(false));
	});

	it.each(["90", "150"])(
		"requires confirmation to leave with a %s draft and preserves it when staying",
		async (draft) => {
			const { user, router, onSaveThreshold } = setup();
			const first = rowFor("First model");
			await user.type(first.getByRole("textbox"), draft);
			if (draft === "150") {
				await user.click(first.getByRole("button", { name: /^Save/ }));
				await user.type(first.getByRole("textbox"), "{Enter}");
				expect(onSaveThreshold).not.toHaveBeenCalled();
			}
			expect(unloadIsBlocked()).toBe(true);
			await user.click(screen.getByRole("link", { name: "General settings" }));
			expect(router.state.location.pathname).toBe("/compaction");
			await user.click(await screen.findByRole("button", { name: "Stay" }));
			await waitFor(() =>
				expect(document.activeElement).toBe(
					screen.getByRole("link", { name: "General settings" }),
				),
			);
			expect(router.state.location.pathname).toBe("/compaction");
			await user.keyboard("{Enter}");
			await user.click(await screen.findByRole("button", { name: "Leave" }));
			expect(router.state.location.pathname).toBe("/general");
			await waitFor(() =>
				expect(document.activeElement).toBe(
					screen.getByRole("link", { name: "General settings" }),
				),
			);
			expect(unloadIsBlocked()).toBe(false);
		},
	);

	it.each(["cancel", "revert", "save", "reset"])(
		"stops warning when %s clears the last draft after a failed refresh",
		async (action) => {
			const { user, router, onSaveThreshold, onResetThreshold } = setup({
				thresholds: [{ model_config_id: "model-1", threshold_percent: 90 }],
				thresholdsError: new Error("Failed to refresh thresholds"),
			});
			const first = rowFor("First model");
			const input = first.getByRole("textbox");
			expect(unloadIsBlocked()).toBe(false);
			await user.clear(input);
			expect(unloadIsBlocked()).toBe(true);
			if (action === "cancel") {
				await user.click(first.getByRole("button", { name: /^Cancel/ }));
			} else if (action === "revert") {
				await user.type(input, "90");
			} else if (action === "save") {
				await user.type(input, "45");
				await user.click(first.getByRole("button", { name: /^Save/ }));
				expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith("model-1", 45);
			} else {
				await user.click(first.getByRole("button", { name: /Reset/ }));
				expect(onResetThreshold).toHaveBeenCalledExactlyOnceWith("model-1");
			}
			await waitFor(() => expect(unloadIsBlocked()).toBe(false));
			await user.click(screen.getByRole("link", { name: "General settings" }));
			expect(router.state.location.pathname).toBe("/general");
		},
	);

	it("protects hidden organization drafts while saving another row", async () => {
		const { user, router, onSaveThreshold } = setup({
			...catalogFor(
				[
					mockModels[0],
					{ ...mockModels[1], organization_id: MockOrganization2.id },
				],
				{ organizations: [MockCompactionOrganization, MockOrganization2] },
			),
		});
		await user.type(rowFor("First model").getByRole("textbox"), "95");
		await user.click(screen.getByRole("combobox"));
		await user.click(
			screen.getByRole("option", {
				name: new RegExp(`${MockOrganization2.display_name}$`),
			}),
		);
		await user.type(rowFor("Second model").getByRole("textbox"), "50");
		await user.click(
			rowFor("Second model").getByRole("button", { name: /^Save/ }),
		);
		expect(onSaveThreshold).toHaveBeenCalledExactlyOnceWith("model-2", 50);
		expect(unloadIsBlocked()).toBe(true);
		await user.click(screen.getByRole("link", { name: "General settings" }));
		expect(router.state.location.pathname).toBe("/compaction");
		await user.click(await screen.findByRole("button", { name: "Stay" }));
		await user.click(await screen.findByRole("combobox"));
		await user.click(
			screen.getByRole("option", {
				name: new RegExp(`${MockCompactionOrganization.display_name}$`),
			}),
		);
		await user.click(
			rowFor("First model").getByRole("button", { name: /^Save/ }),
		);
		expect(onSaveThreshold).toHaveBeenNthCalledWith(2, "model-1", 95);
		await waitFor(() => expect(unloadIsBlocked()).toBe(false));
	});
});
