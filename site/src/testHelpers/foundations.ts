import { HttpResponse, http, type PathParams } from "msw";
import type {
	CreateFoundationBuildRequest,
	FoundationBuild,
} from "#/api/typesGenerated";
import { server } from "./server";

/**
 * Records the requests that create foundation builds and answers each one
 * with `build`.
 */
export const captureFoundationBuildRequests = (build: FoundationBuild) => {
	const requests: CreateFoundationBuildRequest[] = [];
	server.use(
		http.post<PathParams, CreateFoundationBuildRequest>(
			"/api/experimental/foundations/:foundationId/builds",
			async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json(build, { status: 201 });
			},
		),
	);
	return requests;
};
