import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { createMemoryRouter } from "react-router";
import { MockUserOwner } from "#/testHelpers/entities";
import { captureLocationHref } from "#/testHelpers/location";
import {
	render,
	renderWithRouter,
	waitForLoaderToBeRemoved,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import LoginPage from "./LoginPage";

describe("LoginPage", () => {
	let locationHrefSpy: ReturnType<typeof captureLocationHref>;

	beforeEach(() => {
		server.use(
			// Appear logged out
			http.get("/api/v2/users/me", () => {
				return HttpResponse.json({ message: "no user here" }, { status: 401 });
			}),
		);
		locationHrefSpy = captureLocationHref();
	});

	it("shows an error message if SignIn fails", async () => {
		// Given
		const apiErrorMessage = "Something wrong happened";
		server.use(
			// Make login fail
			http.post("/api/v2/users/login", async () => {
				return HttpResponse.json({ message: apiErrorMessage }, { status: 500 });
			}),
		);

		// When
		render(<LoginPage />);
		await waitForLoaderToBeRemoved();
		// The live region exists before the error so screen readers announce it.
		const [errorRegion] = screen.getAllByRole("alert");
		expect(errorRegion).toBeEmptyDOMElement();
		const email = screen.getByLabelText(/Email/);
		const password = screen.getByLabelText(/Password/);
		await userEvent.type(email, "test@coder.com");
		await userEvent.type(password, "password");
		// Click sign-in
		const signInButton = await screen.findByText("Sign in");
		fireEvent.click(signInButton);

		// Then
		await waitFor(() => expect(errorRegion).toHaveTextContent(apiErrorMessage));
	});

	it("sets the document title", async () => {
		render(<LoginPage />);
		await waitForLoaderToBeRemoved();
		expect(document.title).toBe("Sign in to Coder");
	});

	it("associates validation errors with their inputs", async () => {
		// When
		render(<LoginPage />);
		await waitForLoaderToBeRemoved();

		const emailInput = screen.getByLabelText(/Email/);
		const passwordInput = screen.getByLabelText(/Password/);
		expect(emailInput).not.toHaveAttribute("aria-invalid", "true");
		expect(emailInput).not.toHaveAttribute(
			"aria-describedby",
			"signin-email-error",
		);
		expect(passwordInput).not.toHaveAttribute("aria-invalid", "true");
		expect(passwordInput).not.toHaveAttribute(
			"aria-describedby",
			"signin-password-error",
		);

		const alertsBeforeSubmit = screen.getAllByRole("alert");
		const signInButton = await screen.findByText("Sign in");
		fireEvent.click(signInButton);

		// Then
		const emailError = await screen.findByText(
			"Please enter an email address.",
		);
		// Mounted before the error so screen readers announce it.
		expect(alertsBeforeSubmit).toContain(emailError);
		expect(emailInput).toHaveAttribute("aria-invalid", "true");
		expect(emailInput).toHaveAttribute(
			"aria-describedby",
			"signin-email-error",
		);

		const emailErrorElement = document.getElementById("signin-email-error");
		expect(emailErrorElement).toBe(emailError);
		expect(emailErrorElement).toHaveTextContent(
			"Please enter an email address.",
		);

		expect(passwordInput).toHaveAttribute("aria-invalid", "true");
		expect(passwordInput).toHaveAccessibleDescription(
			"Please enter a password.",
		);
	});

	it("does not sign in without a password", async () => {
		const loginRequest = vi.fn();
		server.use(
			http.post("/api/v2/users/login", () => {
				loginRequest();
				return HttpResponse.json({}, { status: 201 });
			}),
		);
		render(<LoginPage />);
		await waitForLoaderToBeRemoved();

		await userEvent.type(screen.getByLabelText(/Email/), "test@example.com");
		await userEvent.click(screen.getByRole("button", { name: "Sign in" }));

		await waitFor(() =>
			expect(screen.getByLabelText(/Password/)).toHaveAccessibleDescription(
				"Please enter a password.",
			),
		);
		expect(loginRequest).not.toHaveBeenCalled();
	});

	it("sends one login request when Sign in is clicked repeatedly", async () => {
		const loginRequest = vi.fn();
		server.use(
			http.post("/api/v2/users/login", () => {
				loginRequest();
				return HttpResponse.json(
					{ session_token: "test-session-token" },
					{ status: 201 },
				);
			}),
		);
		render(<LoginPage />);
		await waitForLoaderToBeRemoved();
		await userEvent.type(screen.getByLabelText(/Email/), "test@coder.com");
		await userEvent.type(screen.getByLabelText(/Password/), "password");
		const signIn = screen.getByRole("button", { name: "Sign in" });
		await userEvent.dblClick(signIn);
		// The stubbed location never loads the destination.
		await waitFor(() => expect(locationHrefSpy).toHaveBeenCalledWith("/"));

		await userEvent.click(signIn);

		expect(loginRequest).toHaveBeenCalledTimes(1);
	});

	it("redirects to the setup page if there is no first user", async () => {
		// Given
		server.use(
			// No first user
			http.get("/api/v2/users/first", () => {
				return new HttpResponse(null, { status: 404 });
			}),
		);

		// When
		renderWithRouter(
			createMemoryRouter(
				[
					{
						path: "/login",
						element: <LoginPage />,
					},
					{
						path: "/setup",
						element: <h1>Setup</h1>,
					},
				],
				{ initialEntries: ["/login"] },
			),
		);

		// Then
		await screen.findByText("Setup");
	});

	it("reloads to the home page after password login without checking authorization", async () => {
		// Given - user is NOT signed in, and the page's CSRF token is stale
		let loggedIn = false;
		server.use(
			http.get("/api/v2/users/me", () => {
				if (!loggedIn) {
					return HttpResponse.json(
						{ message: "no user here" },
						{ status: 401 },
					);
				}
				return HttpResponse.json(MockUserOwner);
			}),
			http.post("/api/v2/users/login", () => {
				loggedIn = true;
				return HttpResponse.json({
					session_token: "test-session-token",
				});
			}),
			http.post("/api/v2/authcheck", () => {
				return new HttpResponse(
					"Something is wrong with your CSRF token. Please refresh the page. If this error persists, try clearing your cookies.",
					{ status: 400 },
				);
			}),
		);

		// When
		renderWithRouter(
			createMemoryRouter(
				[
					{
						path: "/login",
						element: <LoginPage />,
					},
					{
						path: "/",
						element: <h1>Home</h1>,
					},
				],
				{ initialEntries: ["/login"] },
			),
		);

		await waitForLoaderToBeRemoved();

		await userEvent.type(screen.getByLabelText(/Email/), "test@coder.com");
		await userEvent.type(screen.getByLabelText(/Password/), "password");
		await userEvent.click(screen.getByRole("button", { name: "Sign in" }));

		// Then - the page reloads instead of navigating in-app, so nothing on
		// this page uses the stale token.
		await waitFor(() => expect(locationHrefSpy).toHaveBeenCalledWith("/"));
		expect(screen.queryByText("Home")).not.toBeInTheDocument();
	});

	it("does not follow a protocol-relative redirect after password login (CDM-02-001)", async () => {
		// Given - user is NOT signed in
		let loggedIn = false;
		server.use(
			http.get("/api/v2/users/me", () => {
				if (!loggedIn) {
					return HttpResponse.json(
						{ message: "no user here" },
						{ status: 401 },
					);
				}
				return HttpResponse.json(MockUserOwner);
			}),
			http.post("/api/v2/users/login", () => {
				loggedIn = true;
				return HttpResponse.json({
					session_token: "test-session-token",
				});
			}),
		);

		// When - the redirect param decodes to https://cure53.de//cure53.de,
		// whose pathname is the protocol-relative url //cure53.de.
		renderWithRouter(
			createMemoryRouter(
				[
					{
						path: "/login",
						element: <LoginPage />,
					},
					{
						path: "/",
						element: <h1>Home</h1>,
					},
				],
				{
					initialEntries: ["/login?redirect=https://cure53.de/%2fcure53.de"],
				},
			),
		);

		await waitForLoaderToBeRemoved();

		await userEvent.type(screen.getByLabelText(/Email/), "test@coder.com");
		await userEvent.type(screen.getByLabelText(/Password/), "password");
		fireEvent.click(await screen.findByText("Sign in"));

		// Then - the malicious redirect must be replaced with the fallback path.
		await waitFor(() => {
			expect(locationHrefSpy).toHaveBeenCalledWith("/");
		});
		expect(locationHrefSpy).not.toHaveBeenCalledWith(
			expect.stringContaining("//cure53.de"),
		);
	});

	it("redirects to /oauth2/authorize via server-side redirect when signed in", async () => {
		// Given - user is signed in
		server.use(
			http.get("/api/v2/users/me", () => {
				return HttpResponse.json(MockUserOwner);
			}),
		);

		const redirectPath =
			"/oauth2/authorize?client_id=xxx&response_type=code&redirect_uri=https%3A%2F%2Fexample.com%2Fcallback";

		// When
		renderWithRouter(
			createMemoryRouter(
				[
					{
						path: "/login",
						element: <LoginPage />,
					},
				],
				{
					initialEntries: [
						`/login?redirect=${encodeURIComponent(redirectPath)}`,
					],
				},
			),
		);

		// Then - the full redirect path (including query params) must be
		// preserved for the OAuth2 authorization flow to complete.
		await waitFor(() => {
			expect(locationHrefSpy).toHaveBeenCalledWith(redirectPath);
		});
	});

	it("redirects to /oauth2/authorize after successful login when not already signed in", async () => {
		// Given - user is NOT signed in
		let loggedIn = false;
		server.use(
			http.get("/api/v2/users/me", () => {
				if (!loggedIn) {
					return HttpResponse.json(
						{ message: "no user here" },
						{ status: 401 },
					);
				}
				return HttpResponse.json(MockUserOwner);
			}),
			http.post("/api/v2/users/login", () => {
				loggedIn = true;
				return HttpResponse.json({
					session_token: "test-session-token",
				});
			}),
		);

		const redirectPath =
			"/oauth2/authorize?client_id=xxx&response_type=code&redirect_uri=https%3A%2F%2Fexample.com%2Fcallback";

		// When
		renderWithRouter(
			createMemoryRouter(
				[
					{
						path: "/login",
						element: <LoginPage />,
					},
				],
				{
					initialEntries: [
						`/login?redirect=${encodeURIComponent(redirectPath)}`,
					],
				},
			),
		);

		await waitForLoaderToBeRemoved();

		await userEvent.type(screen.getByLabelText(/Email/), "test@coder.com");
		await userEvent.type(screen.getByLabelText(/Password/), "password");
		fireEvent.click(await screen.findByText("Sign in"));

		// Then - the full redirect path (including query params) must be
		// preserved for the OAuth2 authorization flow to complete.
		await waitFor(() => {
			expect(locationHrefSpy).toHaveBeenCalledWith(redirectPath);
		});
	});
});
