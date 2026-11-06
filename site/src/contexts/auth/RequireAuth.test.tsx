import { renderHook, screen, waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { QueryClientProvider } from "react-query";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { MockPermissions, MockUserOwner } from "#/testHelpers/entities";
import {
	createTestQueryClient,
	renderWithAuth,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { AuthContext, type AuthContextValue } from "./AuthProvider";

describe("RequireAuth", () => {
	it("redirects to /login if user is not authenticated", async () => {
		// appear logged out
		server.use(
			http.get("/api/v2/users/me", () => {
				return HttpResponse.json({ message: "no user here" }, { status: 401 });
			}),
		);

		renderWithAuth(<h1>Test</h1>, {
			nonAuthenticatedRoutes: [
				{
					path: "login",
					element: <h1>Login</h1>,
				},
			],
		});

		await screen.findByText("Login");
	});

	it("keeps the query string and heading anchor in the login redirect", async () => {
		server.use(
			http.get("/api/v2/users/me", () => {
				return HttpResponse.json({ message: "no user here" }, { status: 401 });
			}),
		);

		const { router } = renderWithAuth(<h1>Docs</h1>, {
			path: "/templates/:template/docs",
			route: "/templates/windows/docs?version=1#remote-desktop-access",
			nonAuthenticatedRoutes: [{ path: "login", element: <h1>Login</h1> }],
		});

		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/login");
		});
		expect(
			new URLSearchParams(router.state.location.search).get("redirect"),
		).toBe("/templates/windows/docs?version=1#remote-desktop-access");
	});
});

const createAuthWrapper = (override: Partial<AuthContextValue>) => {
	const value = {
		user: undefined,
		isLoading: false,
		isSignedOut: false,
		isSigningOut: false,
		isConfiguringTheFirstUser: false,
		isSignedIn: false,
		isSigningIn: false,
		isUpdatingProfile: false,
		permissions: undefined,
		authMethods: undefined,
		organizationIds: undefined,
		signInError: undefined,
		updateProfileError: undefined,
		signOut: vi.fn(),
		signIn: vi.fn(),
		updateProfile: vi.fn(),
		...override,
	};
	const Wrapper: React.FC<React.PropsWithChildren> = ({ children }) => {
		return (
			<QueryClientProvider client={createTestQueryClient()}>
				<AuthContext.Provider value={value}>{children}</AuthContext.Provider>
			</QueryClientProvider>
		);
	};

	return Wrapper;
};

describe("useAuthenticated", () => {
	it("throws an error if it is used outside of a context with user", () => {
		vi.spyOn(console, "error").mockImplementation(() => {});

		expect(() => {
			renderHook(() => useAuthenticated(), {
				wrapper: createAuthWrapper({ user: undefined }),
			});
		}).toThrow("User is not authenticated.");

		vi.restoreAllMocks();
	});

	it("throws an error if it is used outside of a context with permissions", () => {
		vi.spyOn(console, "error").mockImplementation(() => {});

		expect(() => {
			renderHook(() => useAuthenticated(), {
				wrapper: createAuthWrapper({ user: MockUserOwner }),
			});
		}).toThrow("Permissions are not available.");

		vi.restoreAllMocks();
	});

	it("returns auth context values for authenticated context", () => {
		expect(() => {
			renderHook(() => useAuthenticated(), {
				wrapper: createAuthWrapper({
					user: MockUserOwner,
					permissions: MockPermissions,
				}),
			});
		}).not.toThrow();
	});
});
