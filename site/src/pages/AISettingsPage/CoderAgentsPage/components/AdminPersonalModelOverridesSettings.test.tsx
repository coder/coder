import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { AdminPersonalModelOverridesSettings } from "./AdminPersonalModelOverridesSettings";

describe("AdminPersonalModelOverridesSettings", () => {
	it("calls onRetryAdminSettings when Retry is clicked on load error", async () => {
		const user = userEvent.setup();
		const onRetryAdminSettings = vi.fn();

		render(
			<AdminPersonalModelOverridesSettings
				adminSettings={undefined}
				adminSettingsError={
					new Error("Failed to load personal model overrides.")
				}
				onRetryAdminSettings={onRetryAdminSettings}
				isRetryingAdminSettings={false}
				onSaveAdminSetting={vi.fn()}
				isSavingAdminSetting={false}
				isSaveAdminSettingError={false}
			/>,
		);

		expect(
			screen.getByRole("switch", { name: "Allow personal model overrides" }),
		).toBeDisabled();

		await user.click(screen.getByRole("button", { name: "Retry" }));

		expect(onRetryAdminSettings).toHaveBeenCalledTimes(1);
	});

	it("calls onSaveAdminSetting with toggled value when switched", async () => {
		const user = userEvent.setup();
		const onSaveAdminSetting = vi.fn();

		render(
			<AdminPersonalModelOverridesSettings
				adminSettings={{ allow_users: false }}
				onSaveAdminSetting={onSaveAdminSetting}
				isSavingAdminSetting={false}
				isSaveAdminSettingError={false}
			/>,
		);

		await user.click(
			screen.getByRole("switch", { name: "Allow personal model overrides" }),
		);

		expect(onSaveAdminSetting).toHaveBeenCalledWith({ allow_users: true });
	});
});
