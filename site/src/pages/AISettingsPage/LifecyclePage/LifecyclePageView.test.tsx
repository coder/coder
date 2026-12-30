import { composeStories } from "@storybook/react-vite";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./LifecyclePageView.stories";

const {
	Default,
	DebugErrorCaptureLoadError,
	DebugLoggingForcedByDeployment,
	DirtyDebugLoggingToggle,
} = composeStories(stories);

const errorCaptureProps = (onSave: () => void) => ({
	errorCaptureSettings: { enabled: true },
	isErrorCaptureSettingLoadError: false,
	onSaveErrorCaptureSetting: onSave,
	isSavingErrorCaptureSetting: false,
	isSaveErrorCaptureSettingError: false,
});

describe("LifecyclePageView", () => {
	it("blocks debug setting changes when the deployment forces debug logging", async () => {
		const user = userEvent.setup();
		const onSave = vi.fn();
		const onSaveErrorCapture = vi.fn();
		render(
			<DebugLoggingForcedByDeployment
				onSaveDebugLogging={onSave}
				debugErrorCapture={errorCaptureProps(onSaveErrorCapture)}
			/>,
		);
		await user.click(
			screen.getByRole("switch", {
				name: "Let users record full chat debug logs",
			}),
		);
		await user.click(
			screen.getByRole("switch", { name: "Record unexpected chat errors" }),
		);
		expect(onSave).not.toHaveBeenCalled();
		expect(onSaveErrorCapture).not.toHaveBeenCalled();
	});

	it("saves the per-user debug logging setting when the deployment does not force it", async () => {
		const user = userEvent.setup();
		const onSave = vi.fn();
		render(<DirtyDebugLoggingToggle onSaveDebugLogging={onSave} />);
		await user.click(
			screen.getByRole("switch", {
				name: "Let users record full chat debug logs",
			}),
		);
		expect(onSave).toHaveBeenCalledExactlyOnceWith({ allow_users: true });
	});

	it("saves the error capture setting when toggled off", async () => {
		const user = userEvent.setup();
		const onSave = vi.fn();
		render(<Default debugErrorCapture={errorCaptureProps(onSave)} />);
		await user.click(
			screen.getByRole("switch", { name: "Record unexpected chat errors" }),
		);
		expect(onSave).toHaveBeenCalledExactlyOnceWith({ enabled: false });
	});

	it("does not save the error capture setting when it failed to load", async () => {
		const user = userEvent.setup();
		const onSave = vi.fn();
		render(
			<DebugErrorCaptureLoadError
				debugErrorCapture={{
					...errorCaptureProps(onSave),
					errorCaptureSettings: undefined,
					isErrorCaptureSettingLoadError: true,
				}}
			/>,
		);
		await user.click(
			screen.getByRole("switch", { name: "Record unexpected chat errors" }),
		);
		expect(onSave).not.toHaveBeenCalled();
	});

	it.each([
		{
			label: "Conversation retention period in days",
			invalid: "0",
			valid: "1",
			save: "onSaveRetentionDays",
			request: { retention_days: 1 },
		},
		{
			label: "Conversation retention period in days",
			invalid: "3651",
			valid: "3650",
			save: "onSaveRetentionDays",
			request: { retention_days: 3650 },
		},
		{
			label: "Auto-archive period in days",
			invalid: "0",
			valid: "1",
			save: "onSaveAutoArchiveDays",
			request: { auto_archive_days: 1 },
		},
		{
			label: "Auto-archive period in days",
			invalid: "3651",
			valid: "3650",
			save: "onSaveAutoArchiveDays",
			request: { auto_archive_days: 3650 },
		},
		{
			label: "Chat debug data retention period in days",
			invalid: "0",
			valid: "1",
			save: "onSaveDebugRetentionDays",
			request: { debug_retention_days: 1 },
		},
		{
			label: "Chat debug data retention period in days",
			invalid: "3651",
			valid: "3650",
			save: "onSaveDebugRetentionDays",
			request: { debug_retention_days: 3650 },
		},
		{
			label: "Autostop fallback",
			invalid: "721",
			valid: "720",
			save: "onSaveWorkspaceTTL",
			request: { workspace_ttl_ms: 2_592_000_000 },
		},
	])(
		"rejects $invalid for $label and saves $valid",
		async ({ label, invalid, valid, save, request }) => {
			const user = userEvent.setup();
			const onSave = vi.fn();
			render(<Default {...{ [save]: onSave }} />);
			const input = screen.getByLabelText(label);
			await user.clear(input);
			await user.type(input, invalid);
			await user.tab();
			const button = screen.getByRole("button", { name: "Save" });
			await waitFor(() => expect(button).toBeDisabled());
			expect(input).toHaveAttribute("aria-invalid", "true");
			await user.click(button);
			expect(onSave).not.toHaveBeenCalled();

			await user.clear(input);
			await user.type(input, valid);
			await user.tab();
			await waitFor(() =>
				expect(input).not.toHaveAttribute("aria-invalid", "true"),
			);
			await user.click(screen.getByRole("button", { name: "Save" }));
			await waitFor(() =>
				expect(onSave).toHaveBeenCalledWith(request, expect.anything()),
			);
		},
	);
});
