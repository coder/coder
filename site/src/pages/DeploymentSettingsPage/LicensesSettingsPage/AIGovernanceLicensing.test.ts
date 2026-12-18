import type { GetLicensesResponse } from "#/api/api";
import { MockLicenseResponse } from "#/testHelpers/entities";
import {
	effectiveAiGovernanceLimitForUsageCard,
	licenseShowsAiGovernanceAddOn,
} from "./AIGovernanceLicensing";

const [enterprise, premium] = MockLicenseResponse;

const withGovernance = (
	license: GetLicensesResponse,
	limit: number,
): GetLicensesResponse => ({
	...license,
	claims: {
		...license.claims,
		addons: ["ai_governance"],
		features: { ai_governance_user_limit: limit },
	},
});

describe("AIGovernanceLicensing", () => {
	it("picks the highest applicable Premium license limit and ignores Enterprise licenses", () => {
		const licenses = [
			withGovernance(premium, 750),
			withGovernance(premium, 900),
			withGovernance(enterprise, 1200),
		];

		expect(
			effectiveAiGovernanceLimitForUsageCard(
				{ enabled: false, entitlement: "not_entitled", limit: 0 },
				licenses,
			),
		).toBe(900);
	});

	it("requires both Premium and an explicit claim for the AI Governance add-on", () => {
		expect(licenseShowsAiGovernanceAddOn(withGovernance(premium, 1000))).toBe(
			true,
		);
		expect(
			licenseShowsAiGovernanceAddOn(withGovernance(enterprise, 1000)),
		).toBe(false);
		expect(licenseShowsAiGovernanceAddOn(premium)).toBe(false);
	});

	it("includes expired claims only in grace and never includes future claims", () => {
		const expired = withGovernance(premium, 1000);
		const future = withGovernance(premium, 1200);
		const licenses = [
			withGovernance(premium, 750),
			{
				...expired,
				claims: { ...expired.claims, license_expires: 1660104000 },
			},
			{ ...future, claims: { ...future.claims, nbf: 3420244800 } },
		];

		expect(
			effectiveAiGovernanceLimitForUsageCard(
				{ enabled: true, entitlement: "entitled" },
				licenses,
			),
		).toBe(750);
		expect(
			effectiveAiGovernanceLimitForUsageCard(
				{ enabled: true, entitlement: "grace_period" },
				licenses,
			),
		).toBe(1000);
	});
});
