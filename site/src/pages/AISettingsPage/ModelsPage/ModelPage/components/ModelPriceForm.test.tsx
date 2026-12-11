import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { mockAIModelOrgPrice } from "../../testFixtures";
import { ModelPriceForm, type ModelPriceFormProps } from "./ModelPriceForm";

const renderForm = (props: Partial<ModelPriceFormProps> = {}) => {
	const onSave = vi.fn();
	const onRemove = vi.fn();
	renderComponent(
		<ModelPriceForm
			orgPrice={null}
			onSave={onSave}
			onRemove={onRemove}
			isSaving={false}
			isRemoving={false}
			error={undefined}
			{...props}
		/>,
	);
	return { onSave, onRemove };
};

describe("ModelPriceForm", () => {
	it("saves dollar amounts as micros and blank fields as unset", async () => {
		const user = userEvent.setup();
		const { onSave } = renderForm();

		await user.type(screen.getByLabelText("Input"), "1.25");
		await user.type(screen.getByLabelText("Output"), "10");
		await user.type(screen.getByLabelText("Cache read"), "0.000001");
		await user.click(screen.getByRole("button", { name: "Save price" }));

		expect(onSave).toHaveBeenCalledWith({
			input_price: 1_250_000,
			output_price: 10_000_000,
			cache_read_price: 1,
			cache_write_price: null,
		});
	});

	it("saves an explicit zero as a price of zero", async () => {
		const user = userEvent.setup();
		const { onSave } = renderForm({ orgPrice: mockAIModelOrgPrice });

		await user.type(screen.getByLabelText("Cache write"), "0");
		await user.click(screen.getByRole("button", { name: "Save price" }));

		expect(onSave).toHaveBeenCalledWith({
			...mockAIModelOrgPrice,
			cache_write_price: 0,
		});
	});

	it("doesn't save a price that isn't a dollar amount", async () => {
		const user = userEvent.setup();
		const { onSave } = renderForm();

		for (const value of ["-1", "1e3", "0.0000001"]) {
			await user.clear(screen.getByLabelText("Input"));
			await user.type(screen.getByLabelText("Input"), value);
			await user.click(screen.getByRole("button", { name: "Save price" }));
		}

		expect(onSave).not.toHaveBeenCalled();
	});

	it("removes the organization price", async () => {
		const user = userEvent.setup();
		const { onSave, onRemove } = renderForm({ orgPrice: mockAIModelOrgPrice });

		await user.click(
			screen.getByRole("button", { name: "Remove organization price" }),
		);

		expect(onRemove).toHaveBeenCalledOnce();
		expect(onSave).not.toHaveBeenCalled();
	});

	it("discards cancelled edits, so a later save sends only new ones", async () => {
		const user = userEvent.setup();
		const { onSave } = renderForm({ orgPrice: mockAIModelOrgPrice });

		await user.clear(screen.getByLabelText("Input"));
		await user.type(screen.getByLabelText("Input"), "99");
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		expect(screen.getByLabelText("Input")).toHaveFocus();
		await user.type(screen.getByLabelText("Cache write"), "0");
		await user.click(screen.getByRole("button", { name: "Save price" }));

		expect(onSave).toHaveBeenCalledWith({
			...mockAIModelOrgPrice,
			cache_write_price: 0,
		});
	});
});
