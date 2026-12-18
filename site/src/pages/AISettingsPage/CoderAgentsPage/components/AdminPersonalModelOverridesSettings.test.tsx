import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./AdminPersonalModelOverridesSettings.stories";

const { LoadError, FeatureDisabled } = composeStories(stories);

describe("AdminPersonalModelOverridesSettings", () => {
	it("calls onRetryAdminSettings when Retry is clicked on load error", async () => {
		const user = userEvent.setup();
		const onRetryAdminSettings = vi.fn();

		const onSaveAdminSetting = vi.fn();
		render(
			<LoadError
				onRetryAdminSettings={onRetryAdminSettings}
				onSaveAdminSetting={onSaveAdminSetting}
			/>,
		);

		await user.click(
			screen.getByRole("switch", { name: "Allow personal model overrides" }),
		);
		expect(onSaveAdminSetting).not.toHaveBeenCalled();

		await user.click(screen.getByRole("button", { name: "Retry" }));

		expect(onRetryAdminSettings).toHaveBeenCalledTimes(1);
	});

	it("calls onSaveAdminSetting with toggled value when switched", async () => {
		const user = userEvent.setup();
		const onSaveAdminSetting = vi.fn();

		render(<FeatureDisabled onSaveAdminSetting={onSaveAdminSetting} />);

		await user.click(
			screen.getByRole("switch", { name: "Allow personal model overrides" }),
		);

		expect(onSaveAdminSetting).toHaveBeenCalledWith({ allow_users: true });
	});
});
