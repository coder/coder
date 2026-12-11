import { screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import dayjs from "dayjs";
import type { GetLicensesResponse } from "#/api/api";
import type { Feature } from "#/api/typesGenerated";
import { MockLicenseResponse } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { LicenseCard } from "./LicenseCard";

const EXPIRED_DATE = dayjs("2000-01-01T12:00:00Z").unix();
const FUTURE_START_DATE = dayjs("2099-01-01T12:00:00Z").unix();
const WINNING_ISSUED_AT = dayjs("2026-01-01T12:00:00Z");
const winningUsagePeriod = {
	issued_at: WINNING_ISSUED_AT.toISOString(),
	start: WINNING_ISSUED_AT.toISOString(),
	end: WINNING_ISSUED_AT.add(1, "year").toISOString(),
};

const premiumLicenseWithAgentHours = (
	allocation: number,
	issuedAt = WINNING_ISSUED_AT,
): GetLicensesResponse => ({
	...MockLicenseResponse[1],
	claims: {
		...MockLicenseResponse[1].claims,
		iat: issuedAt.unix(),
		nbf: issuedAt.unix(),
		exp: issuedAt.add(1, "year").unix(),
		features: {
			...MockLicenseResponse[1].claims.features,
			agent_runtime_hours_allocation: allocation,
			...(allocation > 0
				? {
						agent_runtime_hours_limit_soft: Math.floor(allocation * 0.8),
						agent_runtime_hours_limit_hard: Math.floor(allocation * 1.25),
					}
				: {}),
		},
	},
});

const aiGovernanceLicense = (
	overrides: {
		limit?: number;
		expires?: number;
		nbf?: number;
		featureSet?: string;
	} = {},
): GetLicensesResponse => ({
	...MockLicenseResponse[1],
	claims: {
		...MockLicenseResponse[1].claims,
		...(overrides.expires === undefined
			? {}
			: { license_expires: overrides.expires }),
		...(overrides.nbf === undefined ? {} : { nbf: overrides.nbf }),
		...(overrides.featureSet === undefined
			? {}
			: { feature_set: overrides.featureSet }),
		features: {
			...MockLicenseResponse[1].claims.features,
			ai_governance_user_limit: overrides.limit ?? 1000,
		},
		addons: ["ai_governance"],
	},
});

const getMetricValue = (label: string) =>
	screen.getByText(label).parentElement?.nextElementSibling;

const getStatusValue = () => screen.getByText("Status").nextElementSibling;

const getSeatsValue = () => screen.getByText("Seats").nextElementSibling;

const renderLicenseCard = (
	props: Partial<React.ComponentProps<typeof LicenseCard>> = {},
) =>
	render(
		<LicenseCard
			license={MockLicenseResponse[0]}
			userLimitActual={4}
			userLimitLimit={10}
			onRemove={() => null}
			isRemoving={false}
			{...props}
		/>,
	);

const openRemoveDialog = async (user: UserEvent) => {
	await user.click(
		screen.getByRole("button", { name: /show license actions/i }),
	);
	await user.click(await screen.findByRole("menuitem", { name: /remove/i }));
};

describe("LicenseCard", () => {
	it("shows expired removal message for expired licenses", async () => {
		const user = userEvent.setup();
		render(
			<LicenseCard
				license={MockLicenseResponse[3]}
				userLimitActual={1}
				userLimitLimit={10}
				onRemove={() => null}
				isRemoving={false}
			/>,
		);

		await openRemoveDialog(user);

		const dialog = await screen.findByTestId("dialog");
		expect(dialog).toHaveTextContent(/This license has already expired/);
	});

	it("shows disabling features warning for active licenses", async () => {
		const user = userEvent.setup();
		render(
			<LicenseCard
				license={MockLicenseResponse[0]}
				userLimitActual={1}
				userLimitLimit={10}
				onRemove={() => null}
				isRemoving={false}
			/>,
		);

		await openRemoveDialog(user);

		await screen.findByText(
			/Removing this license will disable all Premium features/,
		);
	});

	it("requires typing the license ID before allowing removal", async () => {
		const user = userEvent.setup();
		const onRemove = vi.fn();
		const license = MockLicenseResponse[0];

		render(
			<LicenseCard
				license={license}
				userLimitActual={1}
				userLimitLimit={10}
				onRemove={onRemove}
				isRemoving={false}
			/>,
		);

		await openRemoveDialog(user);

		const dialog = await screen.findByTestId("dialog");
		const dialogScope = within(dialog);
		const confirmButton = dialogScope.getByRole("button", { name: "Remove" });
		expect(confirmButton).toBeDisabled();

		const confirmationInput = dialogScope.getByTestId(
			"delete-dialog-name-confirmation",
		);
		await user.type(confirmationInput, "wrong");
		expect(confirmButton).toBeDisabled();

		await user.clear(confirmationInput);
		await user.type(confirmationInput, String(license.id));
		expect(confirmButton).toBeEnabled();

		await user.click(confirmButton);
		expect(onRemove).toHaveBeenCalledWith(license.id);
	});

	it("collapses and re-expands the products section when toggling the header button", async () => {
		const user = userEvent.setup();
		renderLicenseCard();

		const toggleButton = screen.getByRole("button", { name: /#1/ });
		expect(toggleButton).toHaveAttribute("aria-expanded", "true");
		expect(screen.getByText("Products")).not.toBeNull();

		await user.click(toggleButton);
		await waitFor(() => {
			expect(toggleButton).toHaveAttribute("aria-expanded", "false");
			expect(screen.queryByText("Products")).toBeNull();
		});

		await user.click(toggleButton);
		await waitFor(() => {
			expect(toggleButton).toHaveAttribute("aria-expanded", "true");
			expect(screen.getByText("Products")).not.toBeNull();
		});
	});

	it("marks agent hours as exceeded at the exact allocation boundary", () => {
		const feature: Feature = {
			enabled: true,
			entitlement: "entitled",
			limit: 20000,
			soft_limit: 16000,
			hard_limit: 25000,
			actual: 20000,
			actual_ms: 20_000 * 3_600_000,
			usage_period: winningUsagePeriod,
		};
		renderLicenseCard({
			license: premiumLicenseWithAgentHours(20000),
			agentRuntimeHoursFeature: feature,
		});

		expect(getStatusValue()).toHaveTextContent("Agent Hours exceeded");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"20,000.0 / 20,000",
		);
	});

	it("floors fractional agent hour milliseconds to tenths and flags fractional overage", () => {
		const feature: Feature = {
			enabled: true,
			entitlement: "entitled",
			limit: 20000,
			soft_limit: 16000,
			hard_limit: 25000,
			actual: 20000,
			actual_ms: 20_000 * 3_600_000 + 6 * 60_000,
			usage_period: winningUsagePeriod,
		};
		renderLicenseCard({
			license: premiumLicenseWithAgentHours(20000),
			agentRuntimeHoursFeature: feature,
		});

		expect(getStatusValue()).toHaveTextContent("Agent Hours exceeded");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"20,000.1 / 20,000",
		);
	});

	it("hides merged agent hours usage on a lower-allocation non-winning license", () => {
		renderLicenseCard({
			license: premiumLicenseWithAgentHours(
				10000,
				WINNING_ISSUED_AT.subtract(1, "year"),
			),
			agentRuntimeHoursFeature: {
				enabled: true,
				entitlement: "entitled",
				limit: 20000,
				actual: 16264,
				actual_ms: 16_264 * 3_600_000 + 18 * 60_000,
				usage_period: winningUsagePeriod,
			},
		});

		expect(getStatusValue()).toHaveTextContent("Active");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"\u2014 / 10,000",
		);
	});

	it("does not inherit merged agent hours overage on an older replaced license with the same allocation", () => {
		renderLicenseCard({
			license: premiumLicenseWithAgentHours(
				20000,
				WINNING_ISSUED_AT.subtract(1, "year"),
			),
			agentRuntimeHoursFeature: {
				enabled: true,
				entitlement: "entitled",
				limit: 20000,
				soft_limit: 16000,
				hard_limit: 25000,
				actual: 26000,
				actual_ms: 26_000 * 3_600_000,
				usage_period: winningUsagePeriod,
			},
		});

		expect(getStatusValue()).toHaveTextContent("Active");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"\u2014 / 20,000",
		);
		expect(getMetricValue("Concurrent agents")).toHaveTextContent("Unlimited");
	});

	it("tie-breaks equal issued-at on term end date so shorter-term duplicate hides usage", () => {
		const base = premiumLicenseWithAgentHours(20000);
		renderLicenseCard({
			license: {
				...base,
				claims: {
					...base.claims,
					exp: WINNING_ISSUED_AT.add(6, "month").unix(),
				},
			},
			agentRuntimeHoursFeature: {
				enabled: true,
				entitlement: "entitled",
				limit: 20000,
				soft_limit: 16000,
				hard_limit: 25000,
				actual: 26000,
				actual_ms: 26_000 * 3_600_000,
				usage_period: winningUsagePeriod,
			},
		});

		expect(getStatusValue()).toHaveTextContent("Active");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"\u2014 / 20,000",
		);
		expect(getMetricValue("Concurrent agents")).toHaveTextContent("Unlimited");
	});

	it("suppresses AI Governance overage for an expired license outside grace period", () => {
		renderLicenseCard({
			license: aiGovernanceLicense({ expires: EXPIRED_DATE }),
			aiGovernanceUserFeature: {
				enabled: true,
				entitlement: "entitled",
				actual: 1200,
				limit: 1000,
			},
		});

		expect(getStatusValue()).toHaveTextContent("Expired");
		expect(getSeatsValue()).toHaveTextContent("\u2014 / 1,000");
	});

	it("keeps an expired AI Governance license active and exceeded during grace period", () => {
		renderLicenseCard({
			license: aiGovernanceLicense({ expires: EXPIRED_DATE }),
			aiGovernanceUserFeature: {
				enabled: true,
				entitlement: "grace_period",
				actual: 1200,
				limit: 1000,
			},
		});

		expect(getStatusValue()).toHaveTextContent("Add-on exceeded");
		expect(getSeatsValue()).toHaveTextContent("1,200 / 1,000");
	});

	it("suppresses AI Governance overage for a future-dated license before nbf", () => {
		renderLicenseCard({
			license: aiGovernanceLicense({ nbf: FUTURE_START_DATE }),
			aiGovernanceUserFeature: {
				enabled: true,
				entitlement: "entitled",
				actual: 1200,
				limit: 1000,
			},
		});

		expect(getStatusValue()).toHaveTextContent("Not started");
		expect(getSeatsValue()).toHaveTextContent("\u2014 / 1,000");
	});

	it("hides merged AI Governance seat usage on a non-winning lower-limit license", () => {
		renderLicenseCard({
			license: aiGovernanceLicense({ limit: 500 }),
			aiGovernanceUserFeature: {
				enabled: true,
				entitlement: "entitled",
				actual: 750,
				limit: 1000,
			},
		});

		expect(getStatusValue()).toHaveTextContent("Active");
		expect(getSeatsValue()).toHaveTextContent("\u2014 / 500");
	});

	it("does not render the AI Governance add-on section for Enterprise licenses", () => {
		renderLicenseCard({
			license: aiGovernanceLicense({ featureSet: "enterprise" }),
			aiGovernanceUserFeature: {
				enabled: true,
				entitlement: "entitled",
				actual: 750,
				limit: 1000,
			},
		});

		expect(screen.queryByText("Add-ons")).toBeNull();
		expect(screen.queryByText("AI Governance")).toBeNull();
	});
});
