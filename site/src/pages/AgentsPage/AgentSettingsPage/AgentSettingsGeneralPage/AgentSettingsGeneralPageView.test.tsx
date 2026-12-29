import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { MockUserPreferenceSettings } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./AgentSettingsGeneralPageView.stories";

const { Default, ShowsChatDebugLoggingToggle } = composeStories(stories);

describe("AgentSettingsGeneralPageView", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("toggles the send shortcut preference", async () => {
		let preferences = MockUserPreferenceSettings;
		vi.spyOn(API, "getUserPreferenceSettings").mockImplementation(
			async () => preferences,
		);
		vi.spyOn(API, "updateUserPreferenceSettings").mockImplementation(
			async (request) => {
				preferences = { ...preferences, ...request };
				return preferences;
			},
		);

		const user = userEvent.setup();
		render(<Default />);

		const toggle = await screen.findByRole("switch", {
			name: "Require Cmd/Ctrl+Enter to send messages",
		});
		expect(toggle).not.toBeChecked();

		await user.click(toggle);
		await waitFor(() => {
			expect(API.updateUserPreferenceSettings).toHaveBeenCalledWith({
				agent_chat_send_shortcut: "modifier_enter",
			});
			expect(toggle).toBeChecked();
		});
	});

	it("calls the chat preference handlers when toggling the settings", async () => {
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		const onToggleChime = vi.fn();
		const onToggleNotifications = vi.fn(async () => undefined);
		const user = userEvent.setup();

		render(
			<Default
				onToggleChime={onToggleChime}
				onToggleNotifications={onToggleNotifications}
			/>,
		);

		await user.click(screen.getByRole("switch", { name: "Completion chime" }));
		await user.click(
			screen.getByRole("switch", { name: "Push notifications" }),
		);

		expect(onToggleChime).toHaveBeenCalledTimes(1);
		expect(onToggleNotifications).toHaveBeenCalledTimes(1);
	});

	it("calls onSaveUserDebugLogging when toggling personal chat debug logging", async () => {
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		const onSaveUserDebugLogging = vi.fn();
		const user = userEvent.setup();

		render(
			<ShowsChatDebugLoggingToggle
				onSaveUserDebugLogging={onSaveUserDebugLogging}
			/>,
		);

		const toggle = await screen.findByRole("switch", {
			name: "Enable personal chat debug logging",
		});
		await user.click(toggle);

		await waitFor(() => {
			expect(onSaveUserDebugLogging).toHaveBeenCalledWith({
				debug_logging_enabled: true,
			});
		});
	});
});
