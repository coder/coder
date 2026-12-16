import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import {
	mockAIModelOrgPrice,
	mockAIModelSiteWidePrice,
} from "../../testFixtures";
import { ModelPriceForm, type ModelPriceFormProps } from "./ModelPriceForm";

const renderForm = (props: Partial<ModelPriceFormProps> = {}) => {
	const onSave = vi.fn();
	const onRemove = vi.fn();
	const form = (current: Partial<ModelPriceFormProps>) => (
		<ModelPriceForm
			orgPrice={null}
			siteWidePrice={null}
			onSave={onSave}
			onRemove={onRemove}
			isSaving={false}
			isRemoving={false}
			error={undefined}
			{...current}
		/>
	);
	const { rerender } = renderComponent(form(props));
	return {
		onSave,
		onRemove,
		rerenderForm: (next: Partial<ModelPriceFormProps>) =>
			rerender(form({ ...props, ...next })),
	};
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

	it("removes the organization price while editing it", async () => {
		const user = userEvent.setup();
		const { onSave, onRemove } = renderForm({ orgPrice: mockAIModelOrgPrice });

		await user.clear(screen.getByLabelText("Input"));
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

	it("keeps an edit when the price changes elsewhere, and takes it on cancel", async () => {
		const user = userEvent.setup();
		const { rerenderForm } = renderForm({ orgPrice: mockAIModelOrgPrice });

		rerenderForm({
			orgPrice: { ...mockAIModelOrgPrice, output_price: 7_000_000 },
		});
		expect(screen.getByLabelText("Output")).toHaveValue("7");

		await user.clear(screen.getByLabelText("Input"));
		await user.type(screen.getByLabelText("Input"), "99");
		rerenderForm({
			orgPrice: { ...mockAIModelOrgPrice, output_price: 6_000_000 },
		});
		expect(screen.getByLabelText("Input")).toHaveValue("99");
		expect(screen.getByLabelText("Output")).toHaveValue("7");

		await user.click(screen.getByRole("button", { name: "Cancel" }));
		expect(screen.getByLabelText("Input")).toHaveValue("1");
		expect(screen.getByLabelText("Output")).toHaveValue("6");
	});

	it("takes the saved price after its own save", async () => {
		const user = userEvent.setup();
		const { rerenderForm } = renderForm({ orgPrice: mockAIModelOrgPrice });
		const mockSavedPrice = { ...mockAIModelOrgPrice, input_price: 2_000_000 };

		await user.clear(screen.getByLabelText("Input"));
		await user.type(screen.getByLabelText("Input"), "2");
		await user.click(screen.getByRole("button", { name: "Save price" }));
		rerenderForm({ isSaving: true, orgPrice: mockSavedPrice });
		rerenderForm({ isSaving: false, orgPrice: mockSavedPrice });
		// With no edits left, a later change elsewhere is taken as well.
		rerenderForm({ orgPrice: { ...mockSavedPrice, output_price: 5_000_000 } });

		expect(screen.getByLabelText("Output")).toHaveValue("5");
	});

	it("keeps an edit when a save fails after another price arrived", async () => {
		const user = userEvent.setup();
		const { rerenderForm } = renderForm({ orgPrice: mockAIModelOrgPrice });
		const mockOtherAdminPrice = {
			...mockAIModelOrgPrice,
			output_price: 6_000_000,
		};

		await user.clear(screen.getByLabelText("Input"));
		await user.type(screen.getByLabelText("Input"), "99");
		rerenderForm({ orgPrice: mockOtherAdminPrice });
		await user.click(screen.getByRole("button", { name: "Save price" }));
		rerenderForm({ isSaving: true, orgPrice: mockOtherAdminPrice });
		rerenderForm({
			orgPrice: mockOtherAdminPrice,
			error: new Error("Failed to save the price."),
		});

		expect(screen.getByLabelText("Input")).toHaveValue("99");
		expect(screen.getByLabelText("Output")).toHaveValue("8");
	});

	it("takes a price changed elsewhere after an edit that keeps the price", async () => {
		const user = userEvent.setup();
		const { rerenderForm } = renderForm({ orgPrice: mockAIModelOrgPrice });

		await user.clear(screen.getByLabelText("Input"));
		await user.type(screen.getByLabelText("Input"), "1.00");
		rerenderForm({
			orgPrice: { ...mockAIModelOrgPrice, input_price: 3_000_000 },
		});

		expect(screen.getByLabelText("Input")).toHaveValue("3");
	});

	it("doesn't copy the site-wide price into a new organization price", async () => {
		const user = userEvent.setup();
		const { onSave } = renderForm({ siteWidePrice: mockAIModelSiteWidePrice });

		await user.type(screen.getByLabelText("Output"), "4");
		await user.click(screen.getByRole("button", { name: "Save price" }));

		expect(onSave).toHaveBeenCalledWith({
			input_price: null,
			output_price: 4_000_000,
			cache_read_price: null,
			cache_write_price: null,
		});
	});

	it("doesn't save a price too large to store", async () => {
		const user = userEvent.setup();
		const { onSave } = renderForm();

		await user.type(screen.getByLabelText("Input"), "9007199255");
		await user.click(screen.getByRole("button", { name: "Save price" }));

		expect(onSave).not.toHaveBeenCalled();
	});
});
