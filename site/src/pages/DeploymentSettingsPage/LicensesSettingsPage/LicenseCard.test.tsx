import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import dayjs from "dayjs";
import { MockLicenseResponse } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { LicenseCard } from "./LicenseCard";
import * as stories from "./LicenseCard.stories";

const {
	Default,
	PremiumWithAgentHoursExceeded,
	LowerAgentHoursCardUsesMergedEntitlement,
	ExpiredAIGovernanceOverageShowsExpired,
	FutureAIGovernanceUsageShowsNoCurrentSeats,
	LowerLimitCardUsesMergedEntitlement,
	PremiumWithAIGovernance,
} = composeStories(stories);

const renderAgentHours = ({
	actual,
	extraMinutes = 0,
	dates,
}: {
	actual: number;
	extraMinutes?: number;
	dates?: { iat?: number; nbf?: number; exp?: number };
}) => {
	const { license, agentRuntimeHoursFeature } =
		PremiumWithAgentHoursExceeded.args;
	if (!license || !agentRuntimeHoursFeature) {
		throw new Error("Expected a Premium license with agent hours");
	}
	render(
		<PremiumWithAgentHoursExceeded
			license={{ ...license, claims: { ...license.claims, ...dates } }}
			agentRuntimeHoursFeature={{
				...agentRuntimeHoursFeature,
				actual,
				actual_ms: actual * 3_600_000 + extraMinutes * 60_000,
			}}
		/>,
	);
};

const getMetricValue = (label: string) =>
	screen.getByText(label).parentElement?.nextElementSibling;

const getStatusValue = () => screen.getByText("Status").nextElementSibling;

const getSeatsValue = () => screen.getByText("Seats").nextElementSibling;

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
		render(<Default />);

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
		renderAgentHours({ actual: 20_000 });

		expect(getStatusValue()).toHaveTextContent("Agent Hours exceeded");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"20,000.0 / 20,000",
		);
	});

	it("floors fractional agent hour milliseconds to tenths and flags fractional overage", () => {
		renderAgentHours({ actual: 20_000, extraMinutes: 6 });

		expect(getStatusValue()).toHaveTextContent("Agent Hours exceeded");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"20,000.1 / 20,000",
		);
	});

	it("hides merged agent hours usage on a lower-allocation non-winning license", () => {
		render(<LowerAgentHoursCardUsesMergedEntitlement />);

		expect(getStatusValue()).toHaveTextContent("Active");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"\u2014 / 10,000",
		);
	});

	it("does not inherit merged agent hours overage on an older replaced license with the same allocation", () => {
		const issuedAt = dayjs("2025-01-01T12:00:00Z");
		renderAgentHours({
			actual: 26_000,
			dates: {
				iat: issuedAt.unix(),
				nbf: issuedAt.unix(),
				exp: issuedAt.add(1, "year").unix(),
			},
		});

		expect(getStatusValue()).toHaveTextContent("Active");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"\u2014 / 20,000",
		);
		expect(getMetricValue("Concurrent agents")).toHaveTextContent("Unlimited");
	});

	it("tie-breaks equal issued-at on term end date so shorter-term duplicate hides usage", () => {
		renderAgentHours({
			actual: 26_000,
			dates: { exp: dayjs("2026-07-01T12:00:00Z").unix() },
		});

		expect(getStatusValue()).toHaveTextContent("Active");
		expect(getMetricValue("Total Agent Hours")).toHaveTextContent(
			"\u2014 / 20,000",
		);
		expect(getMetricValue("Concurrent agents")).toHaveTextContent("Unlimited");
	});

	it("suppresses AI Governance overage for an expired license outside grace period", () => {
		render(<ExpiredAIGovernanceOverageShowsExpired />);

		expect(getStatusValue()).toHaveTextContent("Expired");
		expect(getSeatsValue()).toHaveTextContent("\u2014 / 1,000");
	});

	it("keeps an expired AI Governance license active and exceeded during grace period", () => {
		render(
			<ExpiredAIGovernanceOverageShowsExpired
				aiGovernanceUserFeature={{
					enabled: true,
					entitlement: "grace_period",
					actual: 1200,
					limit: 1000,
				}}
			/>,
		);

		expect(getStatusValue()).toHaveTextContent("Add-on exceeded");
		expect(getSeatsValue()).toHaveTextContent("1,200 / 1,000");
	});

	it("suppresses AI Governance overage for a future-dated license before nbf", () => {
		render(
			<FutureAIGovernanceUsageShowsNoCurrentSeats
				aiGovernanceUserFeature={{
					enabled: true,
					entitlement: "entitled",
					actual: 1200,
					limit: 1000,
				}}
			/>,
		);

		expect(getStatusValue()).toHaveTextContent("Not started");
		expect(getSeatsValue()).toHaveTextContent("\u2014 / 1,000");
	});

	it("hides merged AI Governance seat usage on a non-winning lower-limit license", () => {
		render(<LowerLimitCardUsesMergedEntitlement />);

		expect(getStatusValue()).toHaveTextContent("Active");
		expect(getSeatsValue()).toHaveTextContent("\u2014 / 500");
	});

	it("does not render the AI Governance add-on section for Enterprise licenses", () => {
		const { license } = PremiumWithAIGovernance.args;
		if (!license) {
			throw new Error("Expected a license with AI Governance");
		}
		render(
			<PremiumWithAIGovernance
				license={{
					...license,
					claims: { ...license.claims, feature_set: "enterprise" },
				}}
			/>,
		);

		expect(screen.queryByText("Add-ons")).toBeNull();
		expect(screen.queryByText("AI Governance")).toBeNull();
	});
});
