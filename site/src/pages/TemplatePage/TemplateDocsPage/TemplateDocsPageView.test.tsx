import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { TemplateDocsPageView } from "./TemplateDocsPageView";

const readme =
	"# Windows workspace\n\n## Remote Desktop Access\n\nConnect.\n\n## Remote Desktop Access\n\nAgain.\n\n##\n\nNo heading text.\n\n## SSH\n\nConnect using SSH.";

const renderView = (route = "/docs") => {
	return renderWithRouter(
		createMemoryRouter(
			[{ path: "/docs", element: <TemplateDocsPageView readme={readme} /> }],
			{ initialEntries: [route] },
		),
	);
};

describe("TemplateDocsPageView", () => {
	beforeEach(() => {
		vi.mocked(HTMLElement.prototype.scrollIntoView).mockClear();
	});

	it("gives duplicate headings unique anchors", () => {
		renderView();
		const headings = screen.getAllByRole("heading", {
			name: /Remote Desktop Access$/,
		});
		expect(headings.map((heading) => heading.id)).toEqual([
			"remote-desktop-access",
			"remote-desktop-access-1",
		]);
	});

	it("names heading links after the heading text", async () => {
		const user = userEvent.setup();
		const { router } = renderView();

		await user.click(
			screen.getByRole("link", { name: "Link to Windows workspace" }),
		);

		expect(router.state.location.hash).toBe("#windows-workspace");
	});

	it("does not link or anchor headings without text", () => {
		renderView();
		const headingLinks = screen
			.getAllByRole("link")
			.map((link) => link.getAttribute("aria-label"));
		expect(headingLinks).toEqual([
			"Link to Windows workspace",
			"Link to Remote Desktop Access",
			"Link to Remote Desktop Access",
			"Link to SSH",
		]);
		const unnamed = screen
			.getAllByRole("heading", { level: 2 })
			.filter((heading) => heading.textContent === "");
		expect(unnamed).toHaveLength(1);
		expect(unnamed[0]).not.toHaveAttribute("id");
	});

	it("lists headings in the table of contents and focuses the chosen one", async () => {
		const user = userEvent.setup();
		const { router } = renderView("/docs?version=1");

		await user.click(screen.getByRole("button", { name: "Table of contents" }));
		const toc = screen.getByRole("navigation", { name: "Table of contents" });
		expect(
			within(toc)
				.getAllByRole("link")
				.map((link) => link.textContent),
		).toEqual([
			"Windows workspace",
			"Remote Desktop Access",
			"Remote Desktop Access",
			"SSH",
		]);
		await user.click(within(toc).getByRole("link", { name: "SSH" }));

		expect(router.state.location.search).toBe("?version=1");
		expect(router.state.location.hash).toBe("#ssh");
		await waitFor(() => {
			expect(screen.getByRole("heading", { name: /SSH$/ })).toHaveFocus();
		});
	});

	it("scrolls to the heading named in the URL on load", async () => {
		renderView("/docs#ssh");

		await waitFor(() => {
			expect(screen.getByRole("heading", { name: /SSH$/ })).toHaveFocus();
		});
		expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalled();
	});
});
