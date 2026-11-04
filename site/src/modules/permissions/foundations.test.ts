import { MockNoPermissions, MockPermissions } from "#/testHelpers/entities";
import { canViewFoundations } from "./foundations";

describe("canViewFoundations", () => {
	it("allows users who can read foundations when the experiment is on", () => {
		expect(canViewFoundations(["foundations"], MockPermissions)).toBe(true);
	});

	it("hides foundations when the experiment is off", () => {
		expect(canViewFoundations([], MockPermissions)).toBe(false);
	});

	it("hides foundations from users who cannot read them", () => {
		expect(
			canViewFoundations(["foundations"], {
				...MockPermissions,
				viewAnyFoundation: false,
			}),
		).toBe(false);
		expect(canViewFoundations(["foundations"], MockNoPermissions)).toBe(false);
	});
});
