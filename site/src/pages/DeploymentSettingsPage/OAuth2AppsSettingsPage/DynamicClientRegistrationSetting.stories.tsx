import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import {
	expect,
	fireEvent,
	fn,
	userEvent,
	waitFor,
	within,
} from "storybook/test";
import { DynamicClientRegistrationSetting } from "./DynamicClientRegistrationSetting";

const meta: Meta<typeof DynamicClientRegistrationSetting> = {
	title:
		"pages/DeploymentSettingsPage/OAuth2AppsSettingsPage/DynamicClientRegistrationSetting",
	component: DynamicClientRegistrationSetting,
	args: {
		enabled: false,
		canEdit: true,
		isUpdating: false,
		onChange: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof DynamicClientRegistrationSetting>;

export const Disabled: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(canvas.getByRole("button", { name: "Enable" })).toBeEnabled();
		// The endpoint is what an admin has to hand a client after enabling.
		await expect(canvas.getByText("/oauth2/register")).toBeVisible();
		// Stated in both states. An admin who has already disabled still needs to
		// know that clients registered earlier were not revoked.
		await expect(
			canvas.getByText(/keep working until an administrator deletes them/),
		).toBeVisible();
	},
};

export const Enabled: Story = {
	args: {
		enabled: true,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(canvas.getByText("Enabled")).toBeVisible();
		await expect(canvas.getByRole("button", { name: "Disable" })).toBeVisible();
		await expect(
			canvas.getByText(/keep working until an administrator deletes them/),
		).toBeVisible();
	},
};

export const ReadOnly: Story = {
	args: {
		canEdit: false,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(canvas.getByRole("button", { name: "Enable" })).toBeDisabled();
		// A disabled button is skipped by Tab and fires no pointer events, so the
		// reason has to be readable on the page rather than attached to it.
		await expect(
			canvas.getByText(/permission to edit deployment configuration/),
		).toBeVisible();
	},
};

export const EnabledReadOnly: Story = {
	args: {
		enabled: true,
		canEdit: false,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(
			canvas.getByRole("button", { name: "Disable" }),
		).toBeDisabled();
		await expect(
			canvas.getByText(/permission to edit deployment configuration/),
		).toBeVisible();
	},
};

export const EnableShowsConfirmationDialog: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: "Enable" }));

		const body = within(canvasElement.ownerDocument.body);
		await body.findByText("Enable Dynamic Client Registration?");
	},
};

export const Updating: Story = {
	args: {
		isUpdating: true,
	},
};

export const UpdatingWhileEnabled: Story = {
	args: {
		enabled: true,
		isUpdating: true,
	},
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		const button = canvas.getByRole("button", { name: "Disable" });

		await expect(button).toHaveAttribute("aria-disabled", "true");
		button.focus();
		await expect(button).toHaveFocus();
		await userEvent.keyboard("{Enter}");
		await expect(args.onChange).not.toHaveBeenCalled();
	},
};

/**
 * Flipping the setting must not cost a keyboard user their place. The button
 * goes inert while the request is in flight rather than disabled, so focus
 * stays on it through the transition and the label change.
 */
export const KeepsFocusWhileUpdating: Story = {
	args: {
		enabled: true,
	},
	render: function Harness(args) {
		const [enabled, setEnabled] = useState(true);
		const [isUpdating, setIsUpdating] = useState(false);
		const [pending, setPending] = useState<boolean | undefined>(undefined);

		return (
			<div className="flex flex-col gap-6">
				{/*
				 * The request ends when the story says so, not when a timer says so.
				 * A timer would race the assertions that require the in-flight state,
				 * and this suite is documented to stall under CPU contention.
				 */}
				<button
					type="button"
					onClick={() => {
						if (pending !== undefined) {
							setEnabled(pending);
							setPending(undefined);
							setIsUpdating(false);
						}
					}}
				>
					Finish request
				</button>

				<DynamicClientRegistrationSetting
					{...args}
					enabled={enabled}
					isUpdating={isUpdating}
					onChange={(next) => {
						setIsUpdating(true);
						setPending(next);
					}}
				/>
			</div>
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const button = canvas.getByRole("button", { name: "Disable" });
		const finish = canvas.getByRole("button", { name: "Finish request" });

		button.focus();
		await userEvent.keyboard("{Enter}");

		// Mid-request, and it stays mid-request until the click below. A `disabled`
		// attribute here would have blurred to <body>.
		await expect(button).toHaveAttribute("aria-disabled", "true");
		await expect(button).toHaveFocus();

		// `fireEvent`, not `userEvent`: clicking with a pointer would move focus to
		// the harness button and destroy the state under test.
		fireEvent.click(finish);

		// The same element becomes the opposite action once the request lands, and
		// focus rides along rather than resetting to the top of the document.
		await waitFor(() => {
			expect(canvas.getByRole("button", { name: "Enable" })).toBeVisible();
		});
		await expect(button).toHaveFocus();
	},
};

export const DisableSkipsConfirmationDialog: Story = {
	args: {
		enabled: true,
	},
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: "Disable" }));

		await expect(args.onChange).toHaveBeenCalledWith(false);
	},
};
