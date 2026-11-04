import { HttpResponse, http } from "msw";
import type {
	AuthorizationCheck,
	AuthorizationRequest,
} from "#/api/typesGenerated";
import { server } from "./server";

/**
 * Answers every authorization check with allow(check), for tests that depend
 * on checks the default handler does not know, such as per-organization ones.
 */
export const mockAuthorizationChecks = (
	allow: (check: AuthorizationCheck) => boolean,
) => {
	server.use(
		http.post("/api/v2/authcheck", async ({ request }) => {
			const { checks } = (await request.json()) as AuthorizationRequest;
			return HttpResponse.json(
				Object.fromEntries(
					Object.entries(checks).map(([key, check]) => [key, allow(check)]),
				),
			);
		}),
	);
};
