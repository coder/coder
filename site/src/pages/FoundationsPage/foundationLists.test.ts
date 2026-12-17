import type { Foundation } from "#/api/typesGenerated";
import { MockOrganization, MockOrganization2 } from "#/testHelpers/entities";
import {
	MockFoundation,
	MockNetworkFoundation,
} from "#/testHelpers/foundations";
import { mergeFoundationLists } from "./foundationLists";

const mockOtherOrganizationFoundation: Foundation = {
	...MockFoundation,
	id: "test-foundation-other",
	organization_id: MockOrganization2.id,
	name: "cluster",
};

describe("mergeFoundationLists", () => {
	it("merges the organizations' lists by organization and then name", () => {
		expect(
			mergeFoundationLists(
				[MockOrganization2, MockOrganization],
				[
					{ data: [mockOtherOrganizationFoundation], error: null },
					{ data: [MockFoundation, MockNetworkFoundation], error: null },
				],
			),
		).toEqual({
			rows: [
				{ organization: MockOrganization, foundation: MockNetworkFoundation },
				{ organization: MockOrganization, foundation: MockFoundation },
				{
					organization: MockOrganization2,
					foundation: mockOtherOrganizationFoundation,
				},
			],
			errors: [],
			isLoading: false,
		});
	});

	it("keeps the rows of one organization when the other's request fails", () => {
		const error = new Error("Unable to list foundations.");

		expect(
			mergeFoundationLists(
				[MockOrganization, MockOrganization2],
				[
					{ data: [MockFoundation], error: null },
					{ data: undefined, error },
				],
			),
		).toEqual({
			rows: [{ organization: MockOrganization, foundation: MockFoundation }],
			errors: [{ organization: MockOrganization2, error }],
			isLoading: false,
		});
	});

	it("keeps the rows of a list whose new read failed, with its error", () => {
		const error = new Error("Unable to list foundations.");

		expect(
			mergeFoundationLists(
				[MockOrganization],
				[{ data: [MockFoundation], error }],
			),
		).toEqual({
			rows: [{ organization: MockOrganization, foundation: MockFoundation }],
			errors: [{ organization: MockOrganization, error }],
			isLoading: false,
		});
	});
});
