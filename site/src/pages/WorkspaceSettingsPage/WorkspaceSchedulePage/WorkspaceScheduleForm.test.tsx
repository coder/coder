import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import { DAYS } from "#/modules/workspaces/WorkspaceSchedule/workspaceSchedule";
import { defaultSchedule } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/schedule";
import { MockTemplate } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { timeZones } from "#/utils/timeZones";
import {
	ttlShutdownAt,
	validationSchema,
	WorkspaceScheduleForm,
	type WorkspaceScheduleFormProps,
	type WorkspaceScheduleFormValues,
} from "./WorkspaceScheduleForm";

const valid: WorkspaceScheduleFormValues = {
	autostartEnabled: true,
	sunday: false,
	monday: true,
	tuesday: true,
	wednesday: true,
	thursday: true,
	friday: true,
	saturday: false,
	startTime: "09:30",
	timezone: "Canada/Eastern",

	autostopEnabled: true,
	ttl: 120,
};

describe("validationSchema", () => {
	it("allows everything to be falsy when switches are off", () => {
		const values: WorkspaceScheduleFormValues = {
			autostartEnabled: false,
			sunday: false,
			monday: false,
			tuesday: false,
			wednesday: false,
			thursday: false,
			friday: false,
			saturday: false,
			startTime: "",
			timezone: "",

			autostopEnabled: false,
			ttl: 0,
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).not.toThrow();
	});

	it("disallows ttl to be negative", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			ttl: -1,
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow(
			expect.objectContaining({ path: "ttl", type: "min" }),
		);
	});

	it("disallows all days-of-week to be false when autostart is enabled", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			sunday: false,
			monday: false,
			tuesday: false,
			wednesday: false,
			thursday: false,
			friday: false,
			saturday: false,
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow(
			"Must set at least one day of week if autostart is enabled.",
		);
	});

	it("disallows empty startTime when autostart is enabled", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			sunday: false,
			monday: true,
			tuesday: false,
			wednesday: false,
			thursday: false,
			friday: false,
			saturday: false,
			startTime: "",
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow(
			"Start time is required when autostart is enabled.",
		);
	});

	it("allows startTime 16:20", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			startTime: "16:20",
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).not.toThrow();
	});

	it("disallows startTime to be H:mm", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			startTime: "9:30",
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow("Time must be in HH:mm format.");
	});

	it("disallows startTime to be HH:m", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			startTime: "09:5",
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow("Time must be in HH:mm format.");
	});

	it("disallows an invalid startTime 24:01", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			startTime: "24:01",
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow("Time must be in HH:mm format.");
	});

	it("disallows an invalid startTime 09:60", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			startTime: "09:60",
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow("Time must be in HH:mm format.");
	});

	it("disallows an invalid timezone Canada/North", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			timezone: "Canada/North",
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow("Invalid timezone.");
	});

	it("validation passes for all timezones", () => {
		for (const zone of timeZones) {
			const values: WorkspaceScheduleFormValues = {
				...valid,
				timezone: zone,
			};
			const validate = () => validationSchema.validateSync(values);
			expect(validate).not.toThrow();
		}
	});

	it("allows a ttl of 7 days", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			ttl: 24 * 7,
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).not.toThrow();
	});

	it("allows a ttl of 30 days", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			ttl: 24 * 30,
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).not.toThrow();
	});

	it("disallows a ttl of 30 days + 1 hour", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			ttl: 24 * 30 + 1,
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).toThrow(
			"Please enter a limit that is less than or equal to 30 days (720 hours).",
		);
	});

	it("allows a ttl of 1.2 hours", () => {
		const values: WorkspaceScheduleFormValues = {
			...valid,
			ttl: 1.2,
		};
		const validate = () => validationSchema.validateSync(values);
		expect(validate).not.toThrow();
	});
});

describe("ttlShutdownAt", () => {
	it.each<[string, number, string]>([
		[
			"Manual shutdown --> manual helper text",
			0,
			"Your workspace will not automatically shut down.",
		],
		[
			"One hour --> helper text shows shutdown after 1 hour",
			1,
			"Your workspace will shut down 1 hour after its next start.",
		],
		[
			"Two hours --> helper text shows shutdown after 2 hours",
			2,
			"Your workspace will shut down 2 hours after its next start.",
		],
		[
			"24 hours --> helper text shows shutdown after 1 day",
			24,
			"Your workspace will shut down 1 day after its next start.",
		],
		[
			"48 hours --> helper text shows shutdown after 2 days",
			48,
			"Your workspace will shut down 2 days after its next start.",
		],
		[
			"1.2 hours --> helper text shows shutdown after 1 hour and 12 minutes",
			1.2,
			"Your workspace will shut down 1 hour and 12 minutes after its next start.",
		],
		[
			"24.2 hours --> helper text shows shutdown after 1 day and 12 minutes",
			24.2,
			"Your workspace will shut down 1 day and 12 minutes after its next start.",
		],
		[
			"0.2 hours --> helper text shows shutdown after 12 minutes",
			0.2,
			"Your workspace will shut down 12 minutes after its next start.",
		],
		[
			"48.258 hours --> helper text shows shutdown after 2 days, 15 minutes and 29 seconds",
			48.258,
			"Your workspace will shut down 2 days, 15 minutes and 29 seconds after its next start.",
		],
	])("%p", (_, ttlHours, expected) => {
		expect(ttlShutdownAt(ttlHours)).toEqual(expected);
	});
});

const defaultFormProps: WorkspaceScheduleFormProps = {
	error: "",
	initialValues: {
		...defaultSchedule(),
		autostartEnabled: true,
		autostopEnabled: true,
		ttl: 24,
	},
	isLoading: false,
	defaultTTL: 24,
	onCancel: () => null,
	onSubmit: () => null,
	template: {
		...MockTemplate,
		allow_user_autostart: true,
		allow_user_autostop: true,
		autostart_requirement: {
			...MockTemplate.autostart_requirement,
			days_of_week: DAYS.map(([day]) => day),
		},
	},
};

describe("templateInheritance", () => {
	it("disables the entire autostart feature appropriately", async () => {
		vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
		const props = {
			...defaultFormProps,
			template: {
				...defaultFormProps.template,
				allow_user_autostart: false,
			},
		};
		render(<WorkspaceScheduleForm {...props} />);

		const autoStartToggle = await screen.findByLabelText("Enable autostart", {
			exact: false,
		});
		expect(autoStartToggle).toBeDisabled();

		const startTimeInput = await screen.findByLabelText("Start time");
		expect(startTimeInput).toBeDisabled();

		const timezoneInput = await screen.findByLabelText("Timezone");
		expect(timezoneInput).toBeDisabled();

		for (const [, , label] of DAYS) {
			const button = await screen.findByRole("button", { name: label });
			expect(button).toBeDisabled();
		}
	});
	it("disables the autostart days of the week appropriately", async () => {
		const enabledDayLabels = ["Saturday", "Sunday"];

		vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
		const props = {
			...defaultFormProps,
			template: {
				...defaultFormProps.template,
				autostart_requirement: {
					...MockTemplate.autostart_requirement,
					days_of_week: ["saturday", "sunday"],
				},
			},
		};

		render(<WorkspaceScheduleForm {...props} />);

		const autoStartToggle = await screen.findByLabelText("Enable autostart", {
			exact: false,
		});
		expect(autoStartToggle).toBeEnabled();

		const startTimeInput = await screen.findByLabelText("Start time");
		expect(startTimeInput).toBeEnabled();

		const timezoneInput = await screen.findByLabelText("Timezone");
		expect(timezoneInput).toBeEnabled();

		for (const [, , label] of DAYS) {
			const button = await screen.findByRole("button", { name: label });
			expect(button).toHaveProperty(
				"disabled",
				!enabledDayLabels.includes(label),
			);
		}
	});
	it("disables the entire autostop feature appropriately", async () => {
		const props = {
			...defaultFormProps,
			template: {
				...defaultFormProps.template,
				allow_user_autostop: false,
			},
		};
		vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
		render(<WorkspaceScheduleForm {...props} />);

		const autoStopToggle = await screen.findByLabelText("Enable autostop", {
			exact: false,
		});
		expect(autoStopToggle).toBeDisabled();

		const ttlInput = await screen.findByLabelText(
			"Time until shutdown (hours)",
		);
		expect(ttlInput).toBeDisabled();
	});
	it("disables secondary autostart fields if main feature switch is toggled off", async () => {
		vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
		render(
			<WorkspaceScheduleForm
				{...defaultFormProps}
				initialValues={{
					...defaultFormProps.initialValues,
					autostartEnabled: false,
				}}
			/>,
		);

		const startTimeInput = await screen.findByLabelText("Start time");
		expect(startTimeInput).toBeDisabled();

		const timezoneInput = await screen.findByLabelText("Timezone");
		expect(timezoneInput).toBeDisabled();

		for (const [, , label] of DAYS) {
			const button = await screen.findByRole("button", { name: label });
			expect(button).toBeDisabled();
		}
	});
	it("disables secondary autostop fields if main feature switch is toggled off", async () => {
		vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
		render(
			<WorkspaceScheduleForm
				{...defaultFormProps}
				initialValues={{
					...defaultFormProps.initialValues,
					autostopEnabled: false,
				}}
			/>,
		);

		const ttlInput = await screen.findByLabelText(
			"Time until shutdown (hours)",
		);
		expect(ttlInput).toBeDisabled();
	});
});

test("form should be enabled when both auto stop and auto start features are disabled, given that the template permits these actions", async () => {
	vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
	render(
		<WorkspaceScheduleForm
			{...defaultFormProps}
			initialValues={{
				...defaultFormProps.initialValues,
				autostopEnabled: false,
				autostartEnabled: false,
			}}
		/>,
	);

	const submitButton = await screen.findByRole("button", {
		name: /save/i,
	});
	expect(submitButton).toBeEnabled();
});

test("form should be disabled when both auto stop and auto start features are disabled at template level", async () => {
	const props = {
		...defaultFormProps,
		template: {
			...defaultFormProps.template,
			allow_user_autostart: false,
			allow_user_autostop: false,
		},
	};
	vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
	render(<WorkspaceScheduleForm {...props} />);

	const submitButton = await screen.findByRole("button", {
		name: /save/i,
	});
	expect(submitButton).toBeDisabled();
});

test("submits the days and start time picked in the form", {
	timeout: 15_000,
}, async () => {
	const user = userEvent.setup();
	const onSubmit = vi.fn();
	render(<WorkspaceScheduleForm {...defaultFormProps} onSubmit={onSubmit} />);

	await user.click(await screen.findByRole("button", { name: "Sunday" }));
	await user.click(screen.getByRole("button", { name: "Monday" }));
	await user.click(screen.getByLabelText("Start time"));
	await user.click(screen.getByRole("option", { name: "7:00 AM" }));
	await user.click(screen.getByRole("button", { name: /save/i }));

	await waitFor(() => expect(onSubmit).toHaveBeenCalled());
	expect(onSubmit.mock.calls[0][0]).toMatchObject({
		sunday: true,
		monday: false,
		startTime: "07:00",
	});
});
