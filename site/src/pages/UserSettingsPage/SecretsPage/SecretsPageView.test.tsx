import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { mockApiError } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./SecretsPageView.stories";

const { Loaded } = composeStories(stories);

const PLACEHOLDER_INPUT = "placeholder input";

const openAddDialog = async (user: ReturnType<typeof userEvent.setup>) => {
	const trigger = screen.getByRole("button", { name: "Add secret" });
	await user.click(trigger);
	return { trigger, dialog: within(await screen.findByRole("dialog")) };
};

describe("SecretsPageView", () => {
	describe("creating secrets", () => {
		it("enables Save only after required fields are filled and discards canceled input", async () => {
			const user = userEvent.setup();
			renderComponent(<Loaded />);
			const { dialog, trigger } = await openAddDialog(user);
			const save = dialog.getByRole("button", { name: "Save" });

			await user.type(dialog.getByLabelText("Name"), "example-secret");
			expect(save).toBeDisabled();
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			expect(save).toBeEnabled();

			await user.click(dialog.getByRole("button", { name: "Cancel" }));
			await waitFor(() => expect(trigger).toHaveFocus());
			const reopened = await openAddDialog(user);
			expect(reopened.dialog.getByLabelText("Name")).toHaveValue("");
			expect(reopened.dialog.getByLabelText("Value")).toHaveValue("");
		});

		it("submits the create payload and returns focus to Add secret", async () => {
			const user = userEvent.setup();
			const onCreateSecret = vi.fn();
			renderComponent(<Loaded onCreateSecret={onCreateSecret} />);
			const { dialog, trigger } = await openAddDialog(user);
			await user.type(dialog.getByLabelText("Name"), "example-secret");
			await user.type(
				dialog.getByLabelText("Environment variable"),
				"EXAMPLE_SECRET",
			);
			await user.type(dialog.getByLabelText("File path"), "~/secrets/example");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			await user.type(dialog.getByLabelText("Description"), "Example secret");
			await user.click(dialog.getByRole("button", { name: "Save" }));

			await waitFor(() => expect(trigger).toHaveFocus());
			expect(onCreateSecret).toHaveBeenCalledExactlyOnceWith({
				name: "example-secret",
				env_name: "EXAMPLE_SECRET",
				file_path: "~/secrets/example",
				value: PLACEHOLDER_INPUT,
				description: "Example secret",
			});
		});

		it("marks a duplicate environment variable invalid until corrected", async () => {
			const user = userEvent.setup();
			const onCreateSecret = vi.fn().mockRejectedValueOnce(
				mockApiError({
					message: "Validation failed.",
					validations: [
						{ field: "env_name", detail: "Variable already in use." },
					],
				}),
			);
			renderComponent(<Loaded onCreateSecret={onCreateSecret} />);
			const { dialog } = await openAddDialog(user);
			await user.type(dialog.getByLabelText("Name"), "duplicate-env");
			const envField = dialog.getByLabelText("Environment variable");
			await user.type(envField, "SERVICE_API_KEY");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			const save = dialog.getByRole("button", { name: "Save" });
			await user.click(save);
			await waitFor(() => expect(envField).toBeInvalid());
			expect(save).toBeDisabled();

			await user.type(envField, "_NEW");
			await user.click(save);
			expect(onCreateSecret).toHaveBeenNthCalledWith(2, {
				name: "duplicate-env",
				env_name: "SERVICE_API_KEY_NEW",
				value: PLACEHOLDER_INPUT,
			});
		});

		it("preserves the entered value when retrying a create conflict with a different name", async () => {
			const user = userEvent.setup();
			const onCreateSecret = vi.fn().mockRejectedValueOnce(
				mockApiError({
					message:
						"A secret with that name, environment variable, or file path already exists.",
				}),
			);
			renderComponent(<Loaded onCreateSecret={onCreateSecret} />);
			const { dialog } = await openAddDialog(user);
			const name = dialog.getByLabelText("Name");
			await user.type(name, "conflict-secret");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			const save = dialog.getByRole("button", { name: "Save" });
			await user.click(save);
			await user.type(name, "-new");
			await user.click(save);
			expect(onCreateSecret).toHaveBeenNthCalledWith(2, {
				name: "conflict-secret-new",
				value: PLACEHOLDER_INPUT,
			});
		});
	});
});
