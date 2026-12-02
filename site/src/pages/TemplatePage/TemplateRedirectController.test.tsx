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

type TemplateNameCase = {
	name: string;
	template: string;
};

describe.each<TemplateNameCase>([
	{ name: "a template name", template: M.MockTemplate.name },
	{ name: "an encoded slash", template: encodeURIComponent("a%2Fb") },
])("$name", ({ template }) => {
	it("redirects from multi-org to single-org", async () => {
		const { router } = renderTemplateRedirectController(
			`/templates/${M.MockTemplate.organization_name}/${template}`,
		);

		await waitFor(() =>
			expect(router.state.location.pathname).toEqual(`/templates/${template}`),
		);
	});

	it("redirects from single-org to multi-org", async () => {
		vi.spyOn(API, "getOrganizations").mockResolvedValueOnce([
			M.MockDefaultOrganization,
			M.MockOrganization2,
		]);

		const { router } = renderTemplateRedirectController(
			`/templates/${template}`,
		);

		await waitFor(() =>
			expect(router.state.location.pathname).toEqual(
				`/templates/${M.MockDefaultOrganization.name}/${template}`,
			),
		);
	});
});
