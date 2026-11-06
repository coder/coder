import { waitFor } from "@testing-library/react";
import { API } from "#/api/api";
import * as M from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { TemplateRedirectController } from "./TemplateRedirectController";

const renderTemplateRedirectController = (route: string) => {
	return renderWithAuth(<TemplateRedirectController />, {
		route,
		path: "/templates/:organization?/:template",
	});
};

it("redirects from multi-org to single-org", async () => {
	const { router } = renderTemplateRedirectController(
		`/templates/${M.MockTemplate.organization_name}/${M.MockTemplate.name}`,
	);

	await waitFor(() =>
		expect(router.state.location.pathname).toEqual(
			`/templates/${M.MockTemplate.name}`,
		),
	);
});

it("redirects from single-org to multi-org", async () => {
	vi.spyOn(API, "getOrganizations").mockResolvedValueOnce([
		M.MockDefaultOrganization,
		M.MockOrganization2,
	]);

	const { router } = renderTemplateRedirectController(
		`/templates/${M.MockTemplate.name}`,
	);

	await waitFor(() =>
		expect(router.state.location.pathname).toEqual(
			`/templates/${M.MockDefaultOrganization.name}/${M.MockTemplate.name}`,
		),
	);
});

it("keeps the query string and heading anchor when removing the organization", async () => {
	const { router } = renderTemplateRedirectController(
		`/templates/${M.MockTemplate.organization_name}/${M.MockTemplate.name}?version=1#remote-desktop-access`,
	);

	await waitFor(() =>
		expect(router.state.location).toMatchObject({
			pathname: `/templates/${M.MockTemplate.name}`,
			search: "?version=1",
			hash: "#remote-desktop-access",
		}),
	);
});

it("keeps the query string and heading anchor when adding the organization", async () => {
	vi.spyOn(API, "getOrganizations").mockResolvedValueOnce([
		M.MockDefaultOrganization,
		M.MockOrganization2,
	]);

	const { router } = renderTemplateRedirectController(
		`/templates/${M.MockTemplate.name}?version=1#remote-desktop-access`,
	);

	await waitFor(() =>
		expect(router.state.location).toMatchObject({
			pathname: `/templates/${M.MockDefaultOrganization.name}/${M.MockTemplate.name}`,
			search: "?version=1",
			hash: "#remote-desktop-access",
		}),
	);
});
