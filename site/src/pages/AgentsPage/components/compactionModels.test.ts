import { describe, expect, it } from "vitest";
import type { ChatModelOverridesResponse } from "#/api/typesGenerated";
import {
	MockCompactionChatModel,
	MockCompactionOrganization,
	MockCompactionOverrides,
} from "#/testHelpers/chatModels";
import { MockOrganization2 } from "#/testHelpers/entities";
import { catalogFor } from "./compactionFixtures";

describe("getCompactionCatalog", () => {
	const error = new Error("Network error");
	const catalog = (
		data: ChatModelOverridesResponse | undefined,
		error: Error | null,
		enabled = true,
	) =>
		catalogFor([{ ...MockCompactionChatModel, enabled }], {
			organizations: [MockOrganization2, MockCompactionOrganization],
			overrides: [
				{ data: undefined, error: null, isPending: true },
				{ data, error, isPending: false },
			],
		});

	it("reports an organization whose first overrides load failed", () => {
		const { rows, unavailable } = catalog(undefined, error);
		expect(rows[0].organization?.trigger).toBeUndefined();
		expect(unavailable).toMatchObject([
			{ id: MockCompactionOrganization.id, error },
		]);
	});

	it.each([null, error])(
		"applies loaded overrides (refetch error: %s)",
		(error) => {
			const result = catalog(MockCompactionOverrides, error);
			expect(result.rows[0].organization?.trigger).toEqual({
				model: MockCompactionChatModel,
				trigger: { thresholdPercent: 80, contextLimit: 20_000 },
				pointTokens: 16_000,
			});
			expect(result.unavailable).toEqual([]);
			expect(result.isPending).toBe(false);
		},
	);

	it("ignores a failed load for an organization without enabled models", () => {
		expect(catalog(undefined, error, false).unavailable).toEqual([]);
	});
});
