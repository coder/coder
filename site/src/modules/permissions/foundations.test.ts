import type { Experiment } from "#/api/typesGenerated";
import { MockNoPermissions, MockPermissions } from "#/testHelpers/entities";
import { canViewFoundations } from "./foundations";

describe("canViewFoundations", () => {
	it.each<[string, Experiment[], boolean, boolean]>([
		["the experiment and the permission", ["foundations"], true, true],
		["the experiment without the permission", ["foundations"], false, false],
		["the permission without the experiment", [], true, false],
	])("decides with %s", (_, experiments, viewAnyFoundation, expected) => {
		const permissions = viewAnyFoundation ? MockPermissions : MockNoPermissions;
		expect(canViewFoundations(experiments, permissions)).toBe(expected);
	});
});
