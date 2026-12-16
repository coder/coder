import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
	LicenseAgentRuntimeHoursClaimsIgnoredWarningText,
	LicenseAgentRuntimeUsageUnavailableErrorText,
} from "#/api/typesGenerated";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
	MockExperiments,
} from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { DashboardContext, type DashboardValue } from "../DashboardProvider";
import { LicenseBanner } from "./LicenseBanner";

const renderLicenseBanner = ({
	errors = [],
	warnings = [],
}: {
	errors?: string[];
	warnings?: string[];
}) => {
	const value: DashboardValue = {
		entitlements: {
			...MockEntitlements,
			has_license: true,
			errors,
			warnings,
		},
		experiments: MockExperiments,
		appearance: MockAppearanceConfig,
		buildInfo: MockBuildInfo,
		organizations: [MockDefaultOrganization],
		showOrganizations: false,
		canViewOrganizationSettings: false,
	};

	return renderComponent(
		<DashboardContext value={value}>
			<LicenseBanner />
		</DashboardContext>,
	);
};

describe("LicenseBanner", () => {
	it.each([
		{
			label: "agent runtime usage unavailable error",
			props: { errors: [LicenseAgentRuntimeUsageUnavailableErrorText] },
			expectedMessage: LicenseAgentRuntimeUsageUnavailableErrorText,
		},
		{
			label: "agent runtime hours claims ignored warning",
			props: { warnings: [LicenseAgentRuntimeHoursClaimsIgnoredWarningText] },
			expectedMessage: LicenseAgentRuntimeHoursClaimsIgnoredWarningText,
		},
	])(
		"classifies $label as a muted diagnostic status notice without a sales link",
		({ props, expectedMessage }) => {
			renderLicenseBanner(props);

			const banner = screen.getByRole("status");
			expect(screen.queryByRole("alert")).toBeNull();
			expect(banner).toHaveTextContent("License notices");
			expect(banner).toHaveTextContent(expectedMessage);
			expect(
				screen.queryByRole("link", { name: /Contact sales@coder\.com/i }),
			).toBeNull();
		},
	);
});
