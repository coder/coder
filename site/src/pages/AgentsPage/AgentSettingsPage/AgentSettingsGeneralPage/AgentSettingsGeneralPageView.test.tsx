import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { AgentChatSendShortcut } from "#/api/typesGenerated";
import { MockUserPreferenceSettings } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import {
	AgentSettingsGeneralPageView,
	type AgentSettingsGeneralPageViewProps,
} from "./AgentSettingsGeneralPageView";

const buildProps = (
	overrides: Partial<AgentSettingsGeneralPageViewProps> = {},
): AgentSettingsGeneralPageViewProps => ({
	userPromptData: {
		custom_prompt: "Prefer concise answers with clear next steps.",
	},
	isLoadingUserPrompt: false,
	userPromptError: undefined,
	onSaveUserPrompt: vi.fn(),
	isSavingUserPrompt: false,
	isSaveUserPromptError: false,
	userDebugLoggingData: {
		debug_logging_enabled: false,
		user_toggle_allowed: false,
		forced_by_deployment: false,
	},
	onSaveUserDebugLogging: vi.fn(),
	isSavingUserDebugLogging: false,
	isSaveUserDebugLoggingError: false,
	...overrides,
});

describe("AgentSettingsGeneralPageView", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("toggles the send shortcut preference", async () => {
		let agentChatSendShortcut: AgentChatSendShortcut =
			MockUserPreferenceSettings.agent_chat_send_shortcut;
		vi.spyOn(API, "getUserPreferenceSettings").mockImplementation(async () => ({
			...MockUserPreferenceSettings,
			agent_chat_send_shortcut: agentChatSendShortcut,
		}));
		const updateUserPreferenceSettings = vi
			.spyOn(API, "updateUserPreferenceSettings")
			.mockImplementation(async (req) => {
				agentChatSendShortcut =
					req.agent_chat_send_shortcut ?? agentChatSendShortcut;
				return {
					...MockUserPreferenceSettings,
					agent_chat_send_shortcut: agentChatSendShortcut,
				};
			});

		const user = userEvent.setup();
		render(<AgentSettingsGeneralPageView {...buildProps()} />);

		const toggle = await screen.findByRole("switch", {
			name: "Require Cmd/Ctrl+Enter to send messages",
		});
		expect(toggle).not.toBeChecked();

		await user.click(toggle);
		await waitFor(() => {
			expect(updateUserPreferenceSettings).toHaveBeenCalledWith({
				agent_chat_send_shortcut: "modifier_enter",
			});
			expect(toggle).toBeChecked();
		});
	});

	it("calls onSaveUserDebugLogging when toggling personal chat debug logging", async () => {
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		const onSaveUserDebugLogging = vi.fn();
		const user = userEvent.setup();

		render(
			<AgentSettingsGeneralPageView
				{...buildProps({
					userDebugLoggingData: {
						debug_logging_enabled: false,
						user_toggle_allowed: true,
						forced_by_deployment: false,
					},
					onSaveUserDebugLogging,
				})}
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
