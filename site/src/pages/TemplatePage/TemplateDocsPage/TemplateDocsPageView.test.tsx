import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { TemplateDocsPageView } from "./TemplateDocsPageView";

const readme = `# README

[Jump](#café)

## Remote **Desktop**

## Remote Desktop

## Café

##

\`\`\`
# Ignore this
\`\`\``;

const renderView = (route = "/docs") =>
	renderWithRouter(
		createMemoryRouter(
			[{ path: "/docs", element: <TemplateDocsPageView readme={readme} /> }],
			{ initialEntries: [route] },
		),
	);

it("focuses the README heading rather than the page wrapper on load", () => {
	vi.mocked(HTMLElement.prototype.scrollIntoView).mockClear();
	renderView("/docs#readme");
	expect(screen.getByRole("heading", { level: 1 })).toHaveFocus();
	expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalled();
});

it("keeps the query and targets the second duplicate via the keyboard", async () => {
	const user = userEvent.setup();
	const { router } = renderView("/docs?foo=1");
	const trigger = screen.getByRole("button", { name: "Table of contents" });
	await user.click(trigger);
	await user.keyboard("{Escape}");
	await waitFor(() => expect(trigger).toHaveFocus());
	await user.click(trigger);
	const toc = within(
		screen.getByRole("navigation", { name: "Table of contents" }),
	);
	const links = toc.getAllByRole("link", { name: "Remote Desktop" });
	links[1].focus();
	await user.keyboard("{Enter}");
	expect(router.state.location).toMatchObject({
		search: "?foo=1",
		hash: "#remote-desktop-1",
	});
	await waitFor(() =>
		expect(
			screen.getAllByRole("heading", { name: "Remote Desktop" })[1],
		).toHaveFocus(),
	);
});

it("navigates to an authored fragment and can revisit it via the permalink", async () => {
	const user = userEvent.setup();
	const { router } = renderView();
	await user.click(screen.getByRole("link", { name: "Jump" }));
	const target = screen.getByRole("heading", { name: /Café$/ });
	await waitFor(() => expect(target).toHaveFocus());
	await user.click(screen.getByRole("link", { name: "Link to Café" }));
	expect(decodeURIComponent(router.state.location.hash)).toBe("#café");
	await waitFor(() => expect(target).toHaveFocus());
});
