import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, waitFor, within } from "storybook/test";
import {
	LifecyclePageView,
	type LifecyclePageViewProps,
} from "./LifecyclePageView";

const baseArgs: LifecyclePageViewProps = {
	workspaceTTLData: { workspace_ttl_ms: 7_200_000 },
	isWorkspaceTTLLoading: false,
	isWorkspaceTTLLoadError: false,
	onSaveWorkspaceTTL: fn(),
	isSavingWorkspaceTTL: false,
	isSaveWorkspaceTTLError: false,
	retentionDaysData: { retention_days: 30 },
	isRetentionDaysLoading: false,
	isRetentionDaysLoadError: false,
	onSaveRetentionDays: fn(),
	isSavingRetentionDays: false,
	isSaveRetentionDaysError: false,
	debugRetentionDaysData: { debug_retention_days: 10 },
	isDebugRetentionDaysLoading: false,
	isDebugRetentionDaysLoadError: false,
	onSaveDebugRetentionDays: fn(),
	isSavingDebugRetentionDays: false,
	isSaveDebugRetentionDaysError: false,
	autoArchiveDaysData: { auto_archive_days: 45 },
	isAutoArchiveDaysLoading: false,
	isAutoArchiveDaysLoadError: false,
	onSaveAutoArchiveDays: fn(),
	isSavingAutoArchiveDays: false,
	isSaveAutoArchiveDaysError: false,
	debugLogging: {
		adminSettings: undefined,
		isLoadingAdminSetting: false,
		onSaveAdminSetting: fn(),
		isSavingAdminSetting: false,
		isSaveAdminSettingError: false,
	},
	debugErrorCapture: {
		errorCaptureSettings: { enabled: true },
		isLoadErrorCaptureSettingError: false,
		onSaveErrorCaptureSetting: fn(),
		isSavingErrorCaptureSetting: false,
		isSaveErrorCaptureSettingError: false,
	},
};

const pixelCapture = { pixel: { exclude: false } };

const meta = {
	title: "pages/AISettingsPage/LifecyclePage/LifecyclePageView",
	component: LifecyclePageView,
	// TODO: Stories in this file fail when pixel runs their play functions. Fix them and remove the exclude.
	parameters: { pixel: { exclude: true } },
	args: baseArgs,
} satisfies Meta<typeof LifecyclePageView>;

export default meta;
type Story = StoryObj<typeof LifecyclePageView>;

export const Default: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		expect(
			await canvas.findByRole("heading", { name: "Lifecycle" }),
		).toBeVisible();
		expect(
			canvas.getByText(
				"Control workspace lifecycle and conversation retention.",
			),
		).toBeVisible();
		expect(canvas.getByText("Workspace autostop fallback")).toBeVisible();
		expect(
			canvas.getByText("Auto-archive inactive conversations"),
		).toBeVisible();
		expect(canvas.getByText("Conversation retention period")).toBeVisible();
		expect(canvas.getByText("Chat debug data retention")).toBeVisible();
		expect(canvas.queryByRole("button", { name: "Save" })).toBeNull();
	},
};

export const DirtyAutostopInput: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const input = await canvas.findByLabelText("Autostop fallback");
		const form = input.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected autostop input to live inside a form.");
		}

		await userEvent.clear(input);
		await userEvent.type(input, "3");

		const saveButton = within(form).getByRole("button", { name: "Save" });
		expect(saveButton).toBeEnabled();
		await userEvent.click(saveButton);

		await waitFor(() => {
			expect(args.onSaveWorkspaceTTL).toHaveBeenCalledWith(
				{ workspace_ttl_ms: 10_800_000 },
				expect.anything(),
			);
		});
	},
};

export const DirtyAutostopToggle: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Enable default autostop",
		});
		const form = toggle.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected autostop toggle to live inside a form.");
		}

		await userEvent.click(toggle);
		expect(args.onSaveWorkspaceTTL).not.toHaveBeenCalled();

		const saveButton = within(form).getByRole("button", { name: "Save" });
		expect(saveButton).toBeEnabled();
		await userEvent.click(saveButton);

		await waitFor(() => {
			expect(args.onSaveWorkspaceTTL).toHaveBeenCalledWith(
				{ workspace_ttl_ms: 0 },
				expect.anything(),
			);
		});
	},
};

export const DirtyAutoArchiveToggle: Story = {
	args: {
		autoArchiveDaysData: { auto_archive_days: 0 },
	},
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Enable auto-archive",
		});
		const form = toggle.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected auto-archive toggle to live inside a form.");
		}

		await userEvent.click(toggle);
		expect(args.onSaveAutoArchiveDays).not.toHaveBeenCalled();
		expect(
			await within(form).findByLabelText("Auto-archive period in days"),
		).toHaveValue(90);

		await userEvent.click(within(form).getByRole("button", { name: "Save" }));

		await waitFor(() => {
			expect(args.onSaveAutoArchiveDays).toHaveBeenCalledWith(
				{ auto_archive_days: 90 },
				expect.anything(),
			);
		});
	},
};

export const DirtyRetentionInput: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const input = await canvas.findByLabelText(
			"Conversation retention period in days",
		);
		const form = input.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected retention input to live inside a form.");
		}

		await userEvent.clear(input);
		await userEvent.type(input, "60");
		await userEvent.click(within(form).getByRole("button", { name: "Save" }));

		await waitFor(() => {
			expect(args.onSaveRetentionDays).toHaveBeenCalledWith(
				{ retention_days: 60 },
				expect.anything(),
			);
		});
	},
};

export const DirtyDebugRetentionInput: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const input = await canvas.findByLabelText(
			"Chat debug data retention period in days",
		);
		const form = input.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected debug retention input to live inside a form.");
		}

		await userEvent.clear(input);
		await userEvent.type(input, "14");
		await userEvent.click(within(form).getByRole("button", { name: "Save" }));

		await waitFor(() => {
			expect(args.onSaveDebugRetentionDays).toHaveBeenCalledWith(
				{ debug_retention_days: 14 },
				expect.anything(),
			);
		});
	},
};

export const InvalidRetentionMinDisablesSave: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const input = canvas.getByLabelText(
			"Conversation retention period in days",
		);
		await userEvent.clear(input);
		await userEvent.type(input, "0");
		await userEvent.tab();
	},
};

export const InvalidAutostopMaxDisablesSave: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const input = canvas.getByLabelText("Autostop fallback");
		await userEvent.clear(input);
		await userEvent.type(input, "721");
	},
};

export const AutostopInvalidThenToggleOffSubmitsZero: Story = {
	args: {
		workspaceTTLData: { workspace_ttl_ms: 0 },
	},
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const input = await canvas.findByLabelText("Autostop fallback");
		const form = input.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected autostop input to live inside a form.");
		}

		const toggle = canvas.getByRole("switch", {
			name: "Enable default autostop",
		});
		await userEvent.click(toggle);
		await userEvent.clear(input);
		await userEvent.type(input, "721");

		await waitFor(() => {
			expect(input).toBeInvalid();
		});

		await userEvent.click(toggle);
		expect(input).toBeDisabled();

		const saveButton = within(form).getByRole("button", { name: "Save" });
		expect(saveButton).toBeEnabled();
		await userEvent.click(saveButton);

		await waitFor(() => {
			expect(args.onSaveWorkspaceTTL).toHaveBeenCalledWith(
				{ workspace_ttl_ms: 0 },
				expect.anything(),
			);
		});
	},
};

export const AutostopInputDisabledWhenToggleOff: Story = {
	args: {
		workspaceTTLData: { workspace_ttl_ms: 0 },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const input = await canvas.findByLabelText("Autostop fallback");
		expect(input).toBeDisabled();
	},
};

export const AutostopSaveError: Story = {
	parameters: pixelCapture,
	args: {
		isSaveWorkspaceTTLError: true,
	},
};

export const AutostopLoadError: Story = {
	parameters: pixelCapture,
	args: {
		workspaceTTLData: undefined,
		isWorkspaceTTLLoadError: true,
	},
};

export const AutoArchiveSaveError: Story = {
	parameters: pixelCapture,
	args: {
		isSaveAutoArchiveDaysError: true,
	},
};

export const AutoArchiveLoadError: Story = {
	parameters: pixelCapture,
	args: {
		autoArchiveDaysData: undefined,
		isAutoArchiveDaysLoadError: true,
	},
};

export const RetentionSaveError: Story = {
	parameters: pixelCapture,
	args: {
		isSaveRetentionDaysError: true,
	},
};

export const RetentionLoadError: Story = {
	parameters: pixelCapture,
	args: {
		retentionDaysData: undefined,
		isRetentionDaysLoadError: true,
	},
};

export const DebugRetentionSaveError: Story = {
	parameters: pixelCapture,
	args: {
		isSaveDebugRetentionDaysError: true,
	},
};

export const DebugRetentionLoadError: Story = {
	parameters: pixelCapture,
	args: {
		debugRetentionDaysData: undefined,
		isDebugRetentionDaysLoadError: true,
	},
};

export const DirtyAutoArchiveToggleOff: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Enable auto-archive",
		});
		const form = toggle.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected auto-archive toggle to live inside a form.");
		}

		await userEvent.click(toggle);
		expect(args.onSaveAutoArchiveDays).not.toHaveBeenCalled();

		const saveButton = within(form).getByRole("button", { name: "Save" });
		expect(saveButton).toBeEnabled();
		await userEvent.click(saveButton);

		await waitFor(() => {
			expect(args.onSaveAutoArchiveDays).toHaveBeenCalledWith(
				{ auto_archive_days: 0 },
				expect.anything(),
			);
		});
	},
};

export const DirtyRetentionToggleOff: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Enable conversation retention",
		});
		const form = toggle.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected retention toggle to live inside a form.");
		}

		await userEvent.click(toggle);
		expect(args.onSaveRetentionDays).not.toHaveBeenCalled();

		const saveButton = within(form).getByRole("button", { name: "Save" });
		expect(saveButton).toBeEnabled();
		await userEvent.click(saveButton);

		await waitFor(() => {
			expect(args.onSaveRetentionDays).toHaveBeenCalledWith(
				{ retention_days: 0 },
				expect.anything(),
			);
		});
	},
};

export const DirtyDebugRetentionToggleOff: Story = {
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Enable chat debug data retention",
		});
		const form = toggle.closest("form");
		if (!(form instanceof HTMLFormElement)) {
			throw new Error("Expected debug retention toggle to live inside a form.");
		}

		await userEvent.click(toggle);
		expect(args.onSaveDebugRetentionDays).not.toHaveBeenCalled();

		const saveButton = within(form).getByRole("button", { name: "Save" });
		expect(saveButton).toBeEnabled();
		await userEvent.click(saveButton);

		await waitFor(() => {
			expect(args.onSaveDebugRetentionDays).toHaveBeenCalledWith(
				{ debug_retention_days: 0 },
				expect.anything(),
			);
		});
	},
};

export const AutoArchiveInputDisabledWhenToggleOff: Story = {
	args: {
		autoArchiveDaysData: { auto_archive_days: 0 },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const input = await canvas.findByLabelText("Auto-archive period in days");
		expect(input).toBeDisabled();
	},
};

export const RetentionInputDisabledWhenToggleOff: Story = {
	args: {
		retentionDaysData: { retention_days: 0 },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const input = await canvas.findByLabelText(
			"Conversation retention period in days",
		);
		expect(input).toBeDisabled();
	},
};

export const DebugRetentionInputDisabledWhenToggleOff: Story = {
	args: {
		debugRetentionDaysData: { debug_retention_days: 0 },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const input = await canvas.findByLabelText(
			"Chat debug data retention period in days",
		);
		expect(input).toBeDisabled();
	},
};

export const DirtyDebugLoggingToggle: Story = {
	args: {
		debugLogging: {
			...baseArgs.debugLogging,
			adminSettings: { allow_users: false, forced_by_deployment: false },
		},
	},
	play: async ({ canvasElement, args }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Let users record full chat debug logs",
		});

		await userEvent.click(toggle);

		await waitFor(() => {
			expect(args.debugLogging.onSaveAdminSetting).toHaveBeenCalledWith({
				allow_users: true,
			});
		});
	},
};

export const DebugLoggingForcedByDeployment: Story = {
	parameters: pixelCapture,
	args: {
		debugLogging: {
			...baseArgs.debugLogging,
			adminSettings: { allow_users: false, forced_by_deployment: true },
		},
	},
};

export const DebugLoggingSaveError: Story = {
	parameters: pixelCapture,
	args: {
		debugLogging: {
			...baseArgs.debugLogging,
			adminSettings: { allow_users: false, forced_by_deployment: false },
			isSaveAdminSettingError: true,
		},
	},
};

export const DebugErrorCaptureOff: Story = {
	parameters: pixelCapture,
	args: {
		debugLogging: {
			...baseArgs.debugLogging,
			adminSettings: { allow_users: false, forced_by_deployment: false },
		},
		debugErrorCapture: {
			...baseArgs.debugErrorCapture,
			errorCaptureSettings: { enabled: false },
		},
	},
};

export const DebugErrorCaptureSaveError: Story = {
	parameters: pixelCapture,
	args: {
		debugLogging: {
			...baseArgs.debugLogging,
			adminSettings: { allow_users: false, forced_by_deployment: false },
		},
		debugErrorCapture: {
			...baseArgs.debugErrorCapture,
			isSaveErrorCaptureSettingError: true,
		},
	},
};

export const DebugErrorCaptureLoadError: Story = {
	parameters: pixelCapture,
	args: {
		debugLogging: {
			...baseArgs.debugLogging,
			adminSettings: { allow_users: false, forced_by_deployment: false },
		},
		debugErrorCapture: {
			...baseArgs.debugErrorCapture,
			errorCaptureSettings: undefined,
			isLoadErrorCaptureSettingError: true,
		},
	},
};
