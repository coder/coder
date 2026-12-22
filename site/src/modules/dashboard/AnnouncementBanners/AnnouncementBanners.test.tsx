import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import type { BannerConfig } from "#/api/typesGenerated";
import { MockAppearanceConfig, MockEntitlements } from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { AnnouncementBanners } from "./AnnouncementBanners";

const renderBanners = (banners: BannerConfig[]) => {
	server.use(
		http.get("/api/v2/entitlements", () =>
			HttpResponse.json({
				...MockEntitlements,
				features: {
					...MockEntitlements.features,
					appearance: { enabled: true, entitlement: "entitled" },
				},
			}),
		),
		http.get("/api/v2/appearance", () =>
			HttpResponse.json({
				...MockAppearanceConfig,
				announcement_banners: banners,
			}),
		),
	);
	renderWithAuth(<AnnouncementBanners />);
};

describe("AnnouncementBanners", () => {
	it("shows one banner at a time and cycles through them", async () => {
		renderBanners([
			{ enabled: true, message: "First notice", background_color: "#FACC15" },
			{ enabled: false, message: "Disabled notice", background_color: "#000" },
			{ enabled: true, message: "Second notice", background_color: "#004852" },
		]);
		const user = userEvent.setup();

		expect(await screen.findByText("First notice")).toBeInTheDocument();
		expect(screen.queryByText("Second notice")).not.toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Next announcement" }));
		expect(screen.getByText("Second notice")).toBeInTheDocument();
		expect(screen.queryByText("First notice")).not.toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Next announcement" }));
		expect(screen.getByText("First notice")).toBeInTheDocument();

		await user.click(
			screen.getByRole("button", { name: "Previous announcement" }),
		);
		expect(screen.getByText("Second notice")).toBeInTheDocument();
	});

	it("hides the controls when there is only one banner", async () => {
		renderBanners([
			{ enabled: true, message: "Only notice", background_color: "#FACC15" },
		]);

		expect(await screen.findByText("Only notice")).toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: "Next announcement" }),
		).not.toBeInTheDocument();
	});
});
