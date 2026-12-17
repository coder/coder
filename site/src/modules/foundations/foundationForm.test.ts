import { foundationFieldsSchema } from "./foundationForm";

describe("foundationFieldsSchema", () => {
	it.each<[string, boolean]>([
		["shared-services", true],
		["8b5d5c0e3f0a4e7b9d2a1c3e5f7a9b0d", false],
	])("takes the name %s: %s", (name, valid) => {
		expect(foundationFieldsSchema.name.isValidSync(name)).toBe(valid);
	});
});
