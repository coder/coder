import { MutationObserver, QueryClient } from "react-query";
import { API } from "#/api/api";
import { MockOrganization, MockOrganization2 } from "#/testHelpers/entities";
import { MockFoundation } from "#/testHelpers/foundations";
import { createFoundation, foundationsByOrganizationKey } from "./foundations";

describe("createFoundation", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("invalidates the foundation list of its organization only", async () => {
		const queryClient = new QueryClient();
		const listKey = foundationsByOrganizationKey(MockOrganization.name);
		const otherListKey = foundationsByOrganizationKey(MockOrganization2.name);
		queryClient.setQueryData(listKey, []);
		queryClient.setQueryData(otherListKey, []);
		vi.spyOn(API.experimental, "createFoundation").mockResolvedValue(
			MockFoundation,
		);

		await new MutationObserver(
			queryClient,
			createFoundation(queryClient),
		).mutate({
			organization: MockOrganization.name,
			request: { name: MockFoundation.name },
		});

		expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(otherListKey)?.isInvalidated).toBe(false);
	});
});
