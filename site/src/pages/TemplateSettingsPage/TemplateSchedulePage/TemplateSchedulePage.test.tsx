import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import {
	MockEntitlementsWithScheduling,
	MockTemplate,
} from "#/testHelpers/entities";
import {
	render,
	renderWithTemplateSettingsLayout,
	waitForLoaderToBeRemoved,
} from "#/testHelpers/renderHelpers";
import {
	getValidationSchema,
	type TemplateScheduleFormValues,
} from "./formHelpers";
import { TemplateScheduleForm } from "./TemplateScheduleForm";
import TemplateSchedulePage from "./TemplateSchedulePage";

beforeEach(() => {
	vi.spyOn(API, "getInboxNotifications").mockResolvedValue({
		notifications: [],
		unread_count: 0,
	});
});

const validFormValues: TemplateScheduleFormValues = {
	default_ttl_ms: 1,
	activity_bump_ms: 1,
	time_til_autostop_notify_ms: 1,
	failure_ttl_ms: 7,
	time_til_dormant_ms: 180,
	time_til_dormant_autodelete_ms: 30,
	update_workspace_last_used_at: false,
	update_workspace_dormant_at: false,
	autostop_requirement_days_of_week: "off",
	autostop_requirement_weeks: 1,
	failure_cleanup_enabled: false,
	inactivity_cleanup_enabled: false,
	dormant_autodeletion_cleanup_enabled: false,
	require_active_version: false,
	autostart_requirement_days_of_week: [
		"monday",
		"tuesday",
		"wednesday",
		"thursday",
		"friday",
		"saturday",
		"sunday",
	],
	disable_everyone_group_access: false,
};

const renderTemplateSchedulePage = async () => {
	renderWithTemplateSettingsLayout(<TemplateSchedulePage />, {
		route: `/templates/${MockTemplate.name}/settings/schedule`,
		path: "/templates/:template/settings/schedule",
	});
	await waitForLoaderToBeRemoved();
};

// Extracts all properties from TemplateScheduleFormValues that have a key that
// ends in _ms, and makes those properties optional. Defined as mapped type to
// ensure this stays in sync as TemplateScheduleFormValues changes
type FillAndSubmitConfig = {
	[Key in keyof TemplateScheduleFormValues as Key extends `${string}_ms`
		? Key
		: never]?: TemplateScheduleFormValues[Key] | undefined;
};

const fillAndSubmitForm = async ({
	default_ttl_ms,
	failure_ttl_ms,
	time_til_dormant_ms,
	time_til_dormant_autodelete_ms,
}: FillAndSubmitConfig) => {
	const user = userEvent.setup();

	if (default_ttl_ms) {
		const defaultTtlField = await screen.findByLabelText(
			"Default autostop (hours)",
		);
		await user.clear(defaultTtlField);
		await user.type(defaultTtlField, default_ttl_ms.toString());
	}

	if (failure_ttl_ms) {
		const failureTtlField = screen.getByRole("switch", {
			name: /Failure Cleanup/i,
		});
		await user.click(failureTtlField);
	}

	if (time_til_dormant_ms) {
		const inactivityTtlField = screen.getByRole("switch", {
			name: /Dormancy threshold/i,
		});
		await user.click(inactivityTtlField);
	}

	if (time_til_dormant_autodelete_ms) {
		const dormancyAutoDeletionField = screen.getByRole("switch", {
			name: /Dormancy Auto-Deletion/i,
		});
		await user.click(dormancyAutoDeletionField);
	}

	const submitButton = screen.getByRole("button", {
		name: /save/i,
	});

	expect(submitButton).not.toBeDisabled();
	await user.click(submitButton);

	// User needs to confirm dormancy and auto-deletion fields.
	const confirmButton = await screen.findByTestId("confirm-button");
	await user.click(confirmButton);
};

// By default, waitFor will lock until it succeeds or the test times out, and
// won't give a very informative error if the test times out. Setting a timeout
// slightly shorter than the test timeout helps give a more informative error
// because Vitest will act as if something specific went wrong rather than
// vaguely handwaving about something taking too long.
function waitForWithCutoff(callback: () => void | Promise<void>) {
	return waitFor(callback, {
		timeout: 4_500,
	});
}

describe("TemplateSchedulePage", () => {
	beforeEach(() => {
		vi.spyOn(API, "getEntitlements").mockResolvedValue(
			MockEntitlementsWithScheduling,
		);
	});

	it("Calls the API when user fills in and submits a form", async () => {
		await renderTemplateSchedulePage();
		vi.spyOn(API, "updateTemplateMeta").mockResolvedValueOnce({
			...MockTemplate,
			...validFormValues,
		});

		await fillAndSubmitForm(validFormValues);
		await waitForWithCutoff(() =>
			expect(API.updateTemplateMeta).toBeCalledTimes(1),
		);

		const updateCall = vi.mocked(API.updateTemplateMeta).mock.calls.at(0);
		if (!updateCall) {
			throw new Error("expected template metadata update");
		}
		expect(updateCall[1]).not.toHaveProperty("agents_allowed");
	}, 15_000);

	it.each([
		{
			name: "disables default autostop while preserving activity bump",
			defaultHours: "0",
			bumpHours: "1",
			allowUserAutostop: true,
			expectedDefault: 0,
			expectedBump: 1000 * 60 * 60,
		},
		{
			name: "disables activity bump while preserving default autostop",
			defaultHours: "8",
			bumpHours: "0",
			allowUserAutostop: true,
			expectedDefault: 8 * 1000 * 60 * 60,
			expectedBump: 0,
		},
		{
			name: "disables both default autostop and activity bump",
			defaultHours: "0",
			bumpHours: "0",
			allowUserAutostop: true,
			expectedDefault: 0,
			expectedBump: 0,
		},
		{
			name: "clears stale activity bump when autostop customization is disabled",
			defaultHours: "0",
			bumpHours: "1",
			allowUserAutostop: false,
			expectedDefault: 0,
			expectedBump: 0,
		},
		{
			name: "converts nonzero autostop and activity bump hours to milliseconds",
			defaultHours: "2",
			bumpHours: "3",
			allowUserAutostop: true,
			expectedDefault: 2 * 1000 * 60 * 60,
			expectedBump: 3 * 1000 * 60 * 60,
		},
	])(
		"$name",
		async ({
			defaultHours,
			bumpHours,
			allowUserAutostop,
			expectedDefault,
			expectedBump,
		}) => {
			const template = {
				...MockTemplate,
				default_ttl_ms: 8 * 1000 * 60 * 60,
				activity_bump_ms: 1000 * 60 * 60,
				allow_user_autostop: allowUserAutostop,
			};
			const onSubmit = vi.fn();
			render(
				<TemplateScheduleForm
					template={template}
					onSubmit={onSubmit}
					onCancel={() => {}}
					isSubmitting={false}
					allowAdvancedScheduling
				/>,
			);
			const user = userEvent.setup();
			const bumpField = screen.getByRole("spinbutton", {
				name: "Activity bump (hours)",
			});
			await user.clear(bumpField);
			await user.type(bumpField, bumpHours);
			const defaultField = screen.getByRole("spinbutton", {
				name: "Default autostop (hours)",
			});
			await user.clear(defaultField);
			await user.type(defaultField, defaultHours);
			await user.click(screen.getByRole("button", { name: "Save" }));

			await waitFor(() => {
				expect(onSubmit).toHaveBeenCalledExactlyOnceWith(
					expect.objectContaining({
						default_ttl_ms: expectedDefault,
						activity_bump_ms: expectedBump,
					}),
				);
			});
		},
	);

	test("default is converted to and from hours", async () => {
		await renderTemplateSchedulePage();

		vi.spyOn(API, "updateTemplateMeta").mockResolvedValueOnce({
			...MockTemplate,
			...validFormValues,
		});

		await fillAndSubmitForm(validFormValues);
		await waitForWithCutoff(() =>
			expect(API.updateTemplateMeta).toBeCalledTimes(1),
		);

		await waitForWithCutoff(() => {
			expect(API.updateTemplateMeta).toBeCalledWith(
				"test-template",
				expect.objectContaining({
					default_ttl_ms: (validFormValues.default_ttl_ms || 0) * 3600000,
				}),
			);
		});
	});

	test("failure, dormancy, and dormancy auto-deletion converted to and from days", async () => {
		await renderTemplateSchedulePage();

		vi.spyOn(API, "updateTemplateMeta").mockResolvedValueOnce({
			...MockTemplate,
			...validFormValues,
		});

		await fillAndSubmitForm(validFormValues);
		await waitForWithCutoff(() =>
			expect(API.updateTemplateMeta).toBeCalledTimes(1),
		);

		await waitForWithCutoff(() => {
			expect(API.updateTemplateMeta).toBeCalledWith(
				"test-template",
				expect.objectContaining({
					failure_ttl_ms: (validFormValues.failure_ttl_ms || 0) * 86400000,
					time_til_dormant_ms:
						(validFormValues.time_til_dormant_ms || 0) * 86400000,
					time_til_dormant_autodelete_ms:
						(validFormValues.time_til_dormant_autodelete_ms || 0) * 86400000,
				}),
			);
		});
	});

	it("allows a default ttl of 7 days", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			default_ttl_ms: 24 * 7,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("allows default ttl of 0", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			default_ttl_ms: 0,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("allows a default ttl of 30 days", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			default_ttl_ms: 24 * 30,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("disallows a default ttl of 30 days + 1 hour", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			default_ttl_ms: 24 * 30 + 1,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).toThrowError(
			"Please enter a limit that is less than or equal to 720 hours (30 days).",
		);
	});

	it("allows a failure ttl of 7 days", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			failure_ttl_ms: 86400000 * 7,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("allows failure ttl of 0", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			failure_ttl_ms: 0,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("disallows a negative failure ttl", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			failure_ttl_ms: -1,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).toThrowError(
			"Failure cleanup days must not be less than 0.",
		);
	});

	it("allows an inactivity ttl of 7 days", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			time_til_dormant_ms: 86400000 * 7,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("allows an inactivity ttl of 0", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			time_til_dormant_ms: 0,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("disallows a negative inactivity ttl", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			time_til_dormant_ms: -1,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).toThrowError(
			"Dormancy threshold must not be less than 0.",
		);
	});

	it("allows a dormancy ttl of 7 days", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			time_til_dormant_autodelete_ms: 86400000 * 7,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("allows a dormancy ttl of 0", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			time_til_dormant_autodelete_ms: 0,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("disallows a negative inactivity ttl", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			time_til_dormant_autodelete_ms: -1,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).toThrowError(
			"Dormancy auto-deletion days must not be less than 0.",
		);
	});

	it("allows an autostop requirement weeks of 1", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			autostop_requirement_days_of_week: "saturday",
			autostop_requirement_weeks: 1,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("allows a autostop requirement weeks of 16", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			autostop_requirement_weeks: 16,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).not.toThrowError();
	});

	it("disallows a autostop requirement weeks of 0", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			autostop_requirement_weeks: 0,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).toThrow(
			expect.objectContaining({
				path: "autostop_requirement_weeks",
				type: "min",
			}),
		);
	});

	it("disallows a autostop requirement weeks of 17", () => {
		const values: TemplateScheduleFormValues = {
			...validFormValues,
			autostop_requirement_weeks: 17,
		};
		const validate = () => getValidationSchema().validateSync(values);
		expect(validate).toThrow(
			expect.objectContaining({
				path: "autostop_requirement_weeks",
				type: "max",
			}),
		);
	});
});
