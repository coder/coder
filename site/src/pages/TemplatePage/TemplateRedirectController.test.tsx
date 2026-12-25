import { waitFor } from "@testing-library/react";
import { createPath } from "react-router";
import { API } from "#/api/api";
import * as M from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { TemplateRedirectController } from "./TemplateRedirectController";

const renderTemplateRedirectController = (route: string, path: string) => {
	return renderWithAuth(<TemplateRedirectController />, { route, path });
};

type TemplatePathCase = {
	name: string;
	templatePath: string;
};

describe.each<TemplatePathCase>([
	{ name: "a template name", templatePath: M.MockTemplate.name },
	{ name: "an encoded slash", templatePath: encodeURIComponent("a%2Fb") },
	{ name: "a subpath", templatePath: `${M.MockTemplate.name}/versions/v1` },
	{
		name: "a document link",
		templatePath: `${M.MockTemplate.name}/docs?doc=RDP.md#connect`,
	},
])("$name", ({ templatePath }) => {
	it("redirects from multi-org to single-org", async () => {
		const { router } = renderTemplateRedirectController(
			`/templates/${M.MockTemplate.organization_name}/${templatePath}`,
			"/templates/:organization/:template/*",
		);

		await waitFor(() =>
			expect(createPath(router.state.location)).toEqual(
				`/templates/${templatePath}`,
			),
		);
	});

	it("redirects from single-org to multi-org", async () => {
		vi.spyOn(API, "getOrganizations").mockResolvedValueOnce([
			M.MockDefaultOrganization,
			M.MockOrganization2,
		]);

		const { router } = renderTemplateRedirectController(
			`/templates/${templatePath}`,
			"/templates/:template/*",
		);

		await waitFor(() =>
			expect(createPath(router.state.location)).toEqual(
				`/templates/${M.MockDefaultOrganization.name}/${templatePath}`,
			),
		);
	});
});
