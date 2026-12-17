import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { createMemoryRouter, RouterProvider } from "react-router";
import { AppProviders } from "#/AppProviders";
import { RequireAuth } from "#/contexts/auth/RequireAuth";
import { MockTemplate, MockTemplateVersion } from "#/testHelpers/entities";
import { server } from "#/testHelpers/server";
import { TemplateLayout } from "../TemplateLayout";
import TemplateFilesPage from "./TemplateFilesPage";

// jsdom's stylesheet parser throws on the highlighter's shadow-DOM styles, and
// the highlighting itself is not under test here.
vi.mock("#/components/SyntaxHighlighter/SyntaxHighlighter", () => ({
	SyntaxHighlighter: () => <div data-testid="syntax-highlighter" />,
}));

test("displays the template files even when there is no previous version", async () => {
	server.use(
		http.get(
			"/api/v2/organizations/:organizationId/templates/:template/versions/:version/previous",
			() => {
				new HttpResponse(null, { status: 404 });
			},
		),
	);

	const router = createMemoryRouter(
		[
			{
				element: <RequireAuth />,
				children: [
					{
						element: <TemplateLayout />,
						children: [
							{
								path: "/templates/:template/files",
								element: <TemplateFilesPage />,
							},
						],
					},
					{
						path: "/templates/:template/versions/:version/edit",
						element: <div />,
					},
				],
			},
		],
		{
			initialEntries: [`/templates/${MockTemplate.name}/files`],
		},
	);
	render(
		<AppProviders>
			<RouterProvider router={router} />
		</AppProviders>,
	);

	await screen.findByTestId("syntax-highlighter");
	await userEvent.click(screen.getByRole("link", { name: "Edit" }));
	expect(router.state.location).toMatchObject({
		pathname: `/templates/${MockTemplate.name}/versions/${MockTemplateVersion.name}/edit`,
		search: "?path=example.tf",
	});
});
