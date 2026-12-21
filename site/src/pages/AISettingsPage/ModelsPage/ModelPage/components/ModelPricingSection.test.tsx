import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import {
	mockAIModelOrgPrice,
	mockAIModelSiteWidePrice,
} from "../../testFixtures";
import type { ModelPricing } from "../modelPricing";
import {
	type ModelPriceEditing,
	ModelPricingSection,
} from "./ModelPricingSection";

const mockPriceEditing: ModelPriceEditing = {
	onSave: vi.fn(),
	onRemove: vi.fn(),
	isSaving: false,
	isRemoving: false,
	error: undefined,
};

describe("ModelPricingSection", () => {
	it("keeps an edit when another admin adds an organization price", async () => {
		const user = userEvent.setup();
		const section = (pricing: ModelPricing) => (
			<ModelPricingSection
				pricing={pricing}
				priceEditing={mockPriceEditing}
				onUnsavedChangesChange={vi.fn()}
			/>
		);
		const { rerender } = renderComponent(
			section({
				kind: "siteWide",
				source: "custom",
				price: mockAIModelSiteWidePrice,
			}),
		);

		await user.type(screen.getByLabelText("Input"), "2");
		rerender(
			section({
				kind: "organization",
				price: mockAIModelOrgPrice,
				siteWidePrice: mockAIModelSiteWidePrice,
			}),
		);

		expect(screen.getByLabelText("Input")).toHaveValue("2");
	});
});
