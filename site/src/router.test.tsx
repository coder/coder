import { render, screen } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { createMemoryRouter, matchRoutes, RouterProvider } from "react-router";
import { expect, it } from "vitest";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { router } from "./router";

it("redirects the old personal skills settings path to the skills page", async () => {
	const oldPath = "/agents/settings/personal-skills";
	const match = matchRoutes(router.routes, oldPath)?.at(-1);
	const memoryRouter = createMemoryRouter(
		[
			{ path: oldPath, element: match?.route.element },
			{ path: "/agents/settings/skills", element: <div>Skills</div> },
		],
		{ initialEntries: [oldPath] },
	);

	render(<RouterProvider router={memoryRouter} />);

	await screen.findByText("Skills");
	expect(memoryRouter.state.location.pathname).toBe("/agents/settings/skills");
});

it.each([
	"/foundations/my-organization/shared-services",
	"/templates/test-template/settings/foundation",
])(
	"makes no foundation request with the foundations experiment off at %s",
	async (path) => {
		const foundationRequests: string[] = [];
		const recordRequest = ({ request }: { request: Request }) => {
			const { pathname } = new URL(request.url);
			if (pathname.includes("/foundations")) {
				foundationRequests.push(pathname);
			}
		};
		server.use(
			http.get(
				"/api/experimental/organizations/:organization/foundations/:foundation",
				() => HttpResponse.json({ message: "Not found." }, { status: 404 }),
			),
		);
		server.events.on("request:start", recordRequest);

		try {
			renderWithRouter(
				createMemoryRouter(router.routes, {
					initialEntries: [path],
				}),
			);
			await screen.findByText("404");
		} finally {
			server.events.removeListener("request:start", recordRequest);
		}

		expect(foundationRequests).toEqual([]);
	},
);
