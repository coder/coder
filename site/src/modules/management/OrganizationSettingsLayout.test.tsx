import { HttpResponse, http } from "msw";
import { useEffect } from "react";
import {
	MockEntitlementsWithMultiOrg,
	MockOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";
import {
	renderWithOrganizationSettingsLayout,
	waitForLoaderToBeRemoved,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";

const onProtectedContentMount = vi.fn();

const ProtectedContent: React.FC = () => {
	useEffect(() => {
		onProtectedContentMount();
	}, []);

	return null;
};

it("does not render an organization the user cannot view", async () => {
	server.use(
		http.get("/api/v2/entitlements", () => {
			return HttpResponse.json(MockEntitlementsWithMultiOrg);
		}),
		http.get("/api/v2/organizations", () => {
			return HttpResponse.json([MockOrganization, MockOrganization2]);
		}),
		http.post("/api/v2/authcheck", () => {
			return HttpResponse.json({
				[`${MockOrganization.id}.viewMembers`]: true,
			});
		}),
	);

	renderWithOrganizationSettingsLayout(<ProtectedContent />, {
		path: "/organizations/:organization",
		route: `/organizations/${MockOrganization2.name}`,
	});

	await waitForLoaderToBeRemoved();
	expect(onProtectedContentMount).not.toHaveBeenCalled();
});
