import { composeStories } from "@storybook/react-vite";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./LifecyclePageView.stories";

const {
	Default,
	InvalidAutostopMaxDisablesSave,
	InvalidRetentionMinDisablesSave,
} = composeStories(stories);

describe("LifecyclePageView", () => {
	it.each([
		{
			Story: InvalidRetentionMinDisablesSave,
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
			Story: InvalidAutostopMaxDisablesSave,
			label: "Autostop fallback",
			invalid: "721",
			valid: "720",
			save: "onSaveWorkspaceTTL",
			request: { workspace_ttl_ms: 2_592_000_000 },
		},
	])(
		"rejects $invalid for $label and saves $valid",
		async ({ Story = Default, label, invalid, valid, save, request }) => {
			const user = userEvent.setup();
			const onSave = vi.fn();
			render(<Story {...{ [save]: onSave }} />);
			const input = screen.getByLabelText(label);
			await user.clear(input);
			await user.type(input, invalid);
			await user.tab();
			const button = screen.getByRole("button", { name: "Save" });
			await waitFor(() => expect(button).toBeDisabled());
			await user.click(button);
			expect(onSave).not.toHaveBeenCalled();

			await user.clear(input);
			await user.type(input, valid);
			await user.tab();
			await user.click(screen.getByRole("button", { name: "Save" }));
			await waitFor(() =>
				expect(onSave).toHaveBeenCalledWith(request, expect.anything()),
			);
		},
	);
});
