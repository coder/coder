import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import {
	LifecyclePageView,
	type LifecyclePageViewProps,
} from "./LifecyclePageView";

const createProps = (
	overrides: Partial<LifecyclePageViewProps> = {},
): LifecyclePageViewProps => ({
	workspaceTTLData: { workspace_ttl_ms: 7_200_000 },
	isWorkspaceTTLLoading: false,
	isWorkspaceTTLLoadError: false,
	onSaveWorkspaceTTL: vi.fn(),
	isSavingWorkspaceTTL: false,
	isSaveWorkspaceTTLError: false,
	retentionDaysData: { retention_days: 30 },
	isRetentionDaysLoading: false,
	isRetentionDaysLoadError: false,
	onSaveRetentionDays: vi.fn(),
	isSavingRetentionDays: false,
	isSaveRetentionDaysError: false,
	debugRetentionDaysData: { debug_retention_days: 10 },
	isDebugRetentionDaysLoading: false,
	isDebugRetentionDaysLoadError: false,
	onSaveDebugRetentionDays: vi.fn(),
	isSavingDebugRetentionDays: false,
	isSaveDebugRetentionDaysError: false,
	autoArchiveDaysData: { auto_archive_days: 45 },
	isAutoArchiveDaysLoading: false,
	isAutoArchiveDaysLoadError: false,
	onSaveAutoArchiveDays: vi.fn(),
	isSavingAutoArchiveDays: false,
	isSaveAutoArchiveDaysError: false,
	debugLoggingData: undefined,
	isDebugLoggingLoading: false,
	onSaveDebugLogging: vi.fn(),
	isSavingDebugLogging: false,
	isSaveDebugLoggingError: false,
	...overrides,
});

const getFormForInput = (input: HTMLElement): HTMLFormElement => {
	const form = input.closest("form");
	if (!(form instanceof HTMLFormElement)) {
		throw new Error("Expected input to live inside a form.");
	}
	return form;
};

describe("LifecyclePageView", () => {
	it.each([
		{
			label: "Conversation retention period in days",
			value: "0",
			expectedError: "Retention period must be at least 1 day.",
		},
		{
			label: "Conversation retention period in days",
			value: "9999",
			expectedError: "Must not exceed 3650 days (~10 years).",
		},
		{
			label: "Auto-archive period in days",
			value: "0",
			expectedError: "Auto-archive period must be at least 1 day.",
		},
		{
			label: "Auto-archive period in days",
			value: "9999",
			expectedError: "Must not exceed 3650 days (~10 years).",
		},
		{
			label: "Chat debug data retention period in days",
			value: "0",
			expectedError: "Debug retention period must be at least 1 day.",
		},
		{
			label: "Chat debug data retention period in days",
			value: "9999",
			expectedError: "Must not exceed 3650 days (~10 years).",
		},
	])(
		"disables Save when $label is set to $value",
		async ({ label, value, expectedError }) => {
			const user = userEvent.setup();
			const props = createProps();
			render(<LifecyclePageView {...props} />);

			const input = screen.getByLabelText(label);
			const form = getFormForInput(input);

			await user.clear(input);
			await user.type(input, value);
			await user.tab();

			const saveButton = within(form).getByRole("button", { name: "Save" });
			await waitFor(() => {
				expect(input).toBeInvalid();
				expect(saveButton).toBeDisabled();
				expect(within(form).getByText(expectedError).textContent).toBe(
					expectedError,
				);
			});
			expect(props.onSaveRetentionDays).not.toHaveBeenCalled();
			expect(props.onSaveAutoArchiveDays).not.toHaveBeenCalled();
			expect(props.onSaveDebugRetentionDays).not.toHaveBeenCalled();
		},
	);

	it("disables Save when autostop fallback exceeds 30 days", async () => {
		const user = userEvent.setup();
		const props = createProps();
		render(<LifecyclePageView {...props} />);

		const input = screen.getByLabelText("Autostop fallback");
		const form = getFormForInput(input);

		await user.clear(input);
		await user.type(input, "721");

		const saveButton = within(form).getByRole("button", { name: "Save" });
		await waitFor(() => {
			expect(input).toBeInvalid();
			expect(saveButton).toBeDisabled();
			expect(
				within(form).getByText(/must not exceed 30 days/i).textContent,
			).toMatch(/must not exceed 30 days/i);
		});
		expect(props.onSaveWorkspaceTTL).not.toHaveBeenCalled();
	});
});
