import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./AdminPersonalModelOverridesSettings.stories";

const { LoadError, FeatureDisabled, FeatureEnabled, LoadingState, Saving } =
	composeStories(stories);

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

	it.each([
		{ Setting: FeatureDisabled, allowUsers: true },
		{ Setting: FeatureEnabled, allowUsers: false },
	])(
		"requests allow_users=$allowUsers when toggled",
		async ({ Setting, allowUsers }) => {
			const user = userEvent.setup();
			const onSaveAdminSetting = vi.fn();
			render(<Setting onSaveAdminSetting={onSaveAdminSetting} />);
			await user.click(
				screen.getByRole("switch", { name: "Allow personal model overrides" }),
			);
			expect(onSaveAdminSetting).toHaveBeenCalledExactlyOnceWith({
				allow_users: allowUsers,
			});
		},
	);

	it.each([
		{ Setting: LoadingState, state: "loading" },
		{ Setting: Saving, state: "saving" },
	])("does not submit a change while $state", async ({ Setting }) => {
		const user = userEvent.setup();
		const onSaveAdminSetting = vi.fn();
		render(<Setting onSaveAdminSetting={onSaveAdminSetting} />);
		await user.click(
			screen.getByRole("switch", { name: "Allow personal model overrides" }),
		);
		expect(onSaveAdminSetting).not.toHaveBeenCalled();
	});
});
