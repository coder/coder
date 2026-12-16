import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import type {
	DeleteExternalAuthByIDResponse,
	ExternalAuth,
} from "#/api/typesGenerated";
import { MockGithubExternalAuth } from "#/testHelpers/entities";
import { captureLocationHref } from "#/testHelpers/location";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import AccountExternalAuthPage from "./AccountExternalAuthPage";

const provider = "github";
const username = "svc-ci";

const renderPage = () =>
	renderWithAuth(<AccountExternalAuthPage />, {
		route: `/external-auth/${provider}/users/${username}`,
		path: "/external-auth/:provider/users/:user",
	});

describe("AccountExternalAuthPage", () => {
	// The caller's own page answers a missing link by starting a sign-in,
	// which would connect the caller's provider account.
	it("does not start a sign-in when the user has no link", async () => {
		const navigate = captureLocationHref();
		server.use(
			http.get(`/api/v2/users/${username}/external-auth/${provider}`, () =>
				HttpResponse.json<ExternalAuth>({
					...MockGithubExternalAuth,
					authenticated: false,
					user: null,
				}),
			),
		);

		renderPage();

		await screen.findByRole("heading", {
			name: `${username} is not connected to GitHub`,
		});
		expect(navigate).not.toHaveBeenCalled();
	});

	it("unlinks the link of that user", async () => {
		const user = userEvent.setup();
		const unlinkedUsers: string[] = [];
		server.use(
			http.get(`/api/v2/users/${username}/external-auth/${provider}`, () =>
				HttpResponse.json(MockGithubExternalAuth),
			),
			http.delete(
				`/api/v2/users/:user/external-auth/${provider}`,
				({ params }) => {
					unlinkedUsers.push(String(params.user));
					return HttpResponse.json<DeleteExternalAuthByIDResponse>({
						token_revoked: true,
					});
				},
			),
		);

		renderPage();

		await user.click(await screen.findByRole("button", { name: "Unlink" }));
		await user.type(
			screen.getByLabelText("Name of the application to unlink"),
			provider,
		);
		await user.click(screen.getByRole("button", { name: "Unlink" }));

		await waitFor(() => {
			expect(unlinkedUsers).toEqual([username]);
		});
	});

	it("returns focus to the Unlink button when the dialog is cancelled", async () => {
		const user = userEvent.setup();
		server.use(
			http.get(`/api/v2/users/${username}/external-auth/${provider}`, () =>
				HttpResponse.json(MockGithubExternalAuth),
			),
		);

		renderPage();

		const unlinkButton = await screen.findByRole("button", { name: "Unlink" });
		await user.click(unlinkButton);
		await user.click(screen.getByRole("button", { name: "Cancel" }));

		await waitFor(() => {
			expect(unlinkButton).toHaveFocus();
		});
	});
});
