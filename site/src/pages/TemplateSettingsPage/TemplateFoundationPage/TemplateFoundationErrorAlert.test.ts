import { explainTemplateFoundationError } from "./TemplateFoundationErrorAlert";

describe("explainTemplateFoundationError", () => {
	it("explains a missing permission", () => {
		expect(explainTemplateFoundationError(403)?.title).toBe(
			"You don't have permission to change this template's foundation",
		);
	});

	it("explains a foundation that is being destroyed", () => {
		expect(explainTemplateFoundationError(409)?.title).toBe(
			"The foundation is being destroyed",
		);
	});

	it("explains invalid and missing foundations", () => {
		expect(explainTemplateFoundationError(400)?.title).toBe(
			"The foundation can't be attached",
		);
		expect(explainTemplateFoundationError(404)?.title).toBe(
			"The template or foundation no longer exists",
		);
	});

	it("leaves other errors to the generic alert", () => {
		expect(explainTemplateFoundationError(500)).toBeUndefined();
		expect(explainTemplateFoundationError(undefined)).toBeUndefined();
	});
});
