import type { GetLicensesResponse } from "#/api/api";
import type { Feature } from "#/api/typesGenerated";
import {
	effectiveAiGovernanceLimitForUsageCard,
	licenseShowsAiGovernanceAddOn,
} from "./AIGovernanceLicensing";

const makeLicense = (
	overrides: {
		id?: number;
		feature_set?: string;
		addons?: string[];
		ai_governance_user_limit?: number;
	} = {},
): GetLicensesResponse => ({
	id: overrides.id ?? 42,
	uploaded_at: "1660104000",
	expires_at: "3420244800",
	uuid: `license-${overrides.id ?? 42}`,
	claims: {
		trial: false,
		all_features: true,
		feature_set: overrides.feature_set ?? "premium",
		version: 1,
		addons: overrides.addons ?? ["ai_governance"],
		features:
			overrides.ai_governance_user_limit === undefined
				? {}
				: { ai_governance_user_limit: overrides.ai_governance_user_limit },
		license_expires: 3420244800,
		nbf: 1660104000,
	},
});

describe("AIGovernanceLicensing", () => {
	it("picks the highest applicable Premium license limit and ignores Enterprise licenses", () => {
		const feature: Feature = {
			enabled: false,
			entitlement: "not_entitled",
		};
		const licenses = [
			makeLicense({ id: 42, ai_governance_user_limit: 750 }),
			makeLicense({ id: 43, ai_governance_user_limit: 900 }),
			makeLicense({
				id: 44,
				feature_set: "enterprise",
				ai_governance_user_limit: 1200,
			}),
		];

		expect(effectiveAiGovernanceLimitForUsageCard(feature, licenses)).toBe(900);
	});

	it("does not show the AI Governance add-on for Enterprise licenses even with addon claims", () => {
		const enterpriseLicense = makeLicense({
			feature_set: "enterprise",
			addons: ["ai_governance"],
			ai_governance_user_limit: 1000,
		});
		const premiumLicense = makeLicense({
			feature_set: "premium",
			addons: ["ai_governance"],
			ai_governance_user_limit: 1000,
		});

		expect(licenseShowsAiGovernanceAddOn(enterpriseLicense)).toBe(false);
		expect(licenseShowsAiGovernanceAddOn(premiumLicense)).toBe(true);
	});
});
