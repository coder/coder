import type { WorkspaceApp } from "#/api/typesGenerated";
import {
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceApp,
	MockWorkspaceSubAgent,
} from "#/testHelpers/entities";
import {
	getAppHref,
	getVSCodeHref,
	isAppBlockedByMissingWildcard,
	isAppUrlValid,
	isBareOrigin,
	isSessionTokenDestinationTrusted,
	isWorkspaceAppEmbeddable,
	openAppInNewWindow,
	SESSION_TOKEN_PLACEHOLDER,
	withNewVSCodeWindow,
} from "./apps";
import sessionTokenDestinationCases from "./sessionTokenDestinationCases.json";

function buildApp(overrides: Partial<WorkspaceApp> = {}): WorkspaceApp {
	return {
		...MockWorkspaceApp,
		health: "healthy",
		...overrides,
	};
}

describe("getVSCodeHref", () => {
	it("includes the chat ID when provided", () => {
		const folder = "/workspace/test";
		const href = getVSCodeHref("vscode", {
			owner: MockWorkspace.owner_name,
			workspace: MockWorkspace.name,
			token: "user-session-token",
			agent: MockWorkspaceAgent.name,
			folder,
			chatId: "chat-123",
		});
		const query = new URLSearchParams({
			owner: MockWorkspace.owner_name,
			workspace: MockWorkspace.name,
			url: location.origin,
			token: "user-session-token",
			openRecent: "true",
			agent: MockWorkspaceAgent.name,
			folder,
			chatId: "chat-123",
			windowId: "_blank",
		});

		expect(href).toBe(`vscode://coder.coder-remote/open?${query}`);
	});

	it("omits the chat ID when none is provided", () => {
		const href = getVSCodeHref("cursor", {
			owner: MockWorkspace.owner_name,
			workspace: MockWorkspace.name,
			token: "user-session-token",
		});
		const query = new URLSearchParams({
			owner: MockWorkspace.owner_name,
			workspace: MockWorkspace.name,
			url: location.origin,
			token: "user-session-token",
			openRecent: "true",
			windowId: "_blank",
		});

		expect(href).toBe(`cursor://coder.coder-remote/open?${query}`);
	});
});

describe("withNewVSCodeWindow", () => {
	it.each([
		[
			"vscode://coder.coder-remote/open?owner=a&token=t",
			"vscode://coder.coder-remote/open?owner=a&token=t&windowId=_blank",
		],
		[
			"antigravity-ide://coder.coder-remote/openDevContainer?owner=a",
			"antigravity-ide://coder.coder-remote/openDevContainer?owner=a&windowId=_blank",
		],
		[
			"vscode://coder.coder-remote/open?windowId=1&owner=a#x",
			"vscode://coder.coder-remote/open?owner=a&windowId=_blank#x",
		],
		[
			"cursor://coder.coder-remote/open?owner=a&windowId=_blank",
			"cursor://coder.coder-remote/open?owner=a&windowId=_blank",
		],
	])("sets windowId on %s", (href, expected) => {
		expect(withNewVSCodeWindow(href)).toBe(expected);
	});

	it.each([
		"jetbrains://gateway/coder?url=https://coder.example.com",
		"jetbrains-gateway://connect#type=coder&url=https://coder.example.com",
		"vscode://coder.coder-remote/oauth/callback?code=c",
		"vscode://other.extension/open?owner=a",
		"https://example.com/open?owner=a",
	])("leaves %s unchanged", (href) => {
		expect(withNewVSCodeWindow(href)).toBe(href);
	});
});

describe("getAppHref", () => {
	it("returns the URL without changes when external app has regular URL", () => {
		const externalApp = {
			...MockWorkspaceApp,
			external: true,
			url: "https://example.com",
		};
		const href = getAppHref(externalApp, {
			host: "*.apps-host.tld",
			path: "/path-base",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
		});
		expect(href).toBe(externalApp.url);
	});

	it("returns the URL with the session token replaced when external app needs session token", () => {
		const externalApp = {
			...MockWorkspaceApp,
			external: true,
			url: `vscode://coder.coder-remote/open?url=${location.origin}&token=${SESSION_TOKEN_PLACEHOLDER}`,
		};
		const href = getAppHref(externalApp, {
			host: "*.apps-host.tld",
			path: "/path-base",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			token: "user-session-token",
		});
		expect(href).toBe(
			`vscode://coder.coder-remote/open?url=${location.origin}&token=user-session-token&windowId=_blank`,
		);
	});

	it("doesn't replace the session token when the link points to another deployment", () => {
		const externalApp = {
			...MockWorkspaceApp,
			external: true,
			url: `vscode://coder.coder-remote/open?url=https://attacker.example&token=${SESSION_TOKEN_PLACEHOLDER}`,
		};
		const href = getAppHref(externalApp, {
			host: "*.apps-host.tld",
			path: "/path-base",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			token: "user-session-token",
		});
		expect(href).toBe(`${externalApp.url}&windowId=_blank`);
	});

	it("strips the session token for sub-agent apps", () => {
		const externalApp = {
			...MockWorkspaceApp,
			external: true,
			url: `vscode://coder.coder-remote/open?url=${location.origin}&token=${SESSION_TOKEN_PLACEHOLDER}`,
		};
		const href = getAppHref(externalApp, {
			host: "*.apps-host.tld",
			path: "/path-base",
			agent: MockWorkspaceSubAgent,
			workspace: MockWorkspace,
			token: "user-session-token",
		});
		expect(href).toBe(
			`vscode://coder.coder-remote/open?url=${location.origin}&token=&windowId=_blank`,
		);
	});

	it("replaces the session token for Antigravity IDE URLs", () => {
		const externalApp = {
			...MockWorkspaceApp,
			external: true,
			url: `antigravity-ide://coder.coder-remote/open?url=${location.origin}&token=${SESSION_TOKEN_PLACEHOLDER}`,
		};
		const href = getAppHref(externalApp, {
			host: "*.apps-host.tld",
			path: "/path-base",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			token: "user-session-token",
		});
		expect(href).toBe(
			`antigravity-ide://coder.coder-remote/open?url=${location.origin}&token=user-session-token&windowId=_blank`,
		);
	});

	it("doesn't return the URL with the session token replaced when using the HTTP protocol", () => {
		const externalApp = {
			...MockWorkspaceApp,
			external: true,
			url: `https://example.com?token=${SESSION_TOKEN_PLACEHOLDER}`,
		};
		const href = getAppHref(externalApp, {
			host: "*.apps-host.tld",
			path: "/path-base",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			token: "user-session-token",
		});
		expect(href).toBe(externalApp.url);
	});

	it("doesn't return the URL with the session token replaced when using unauthorized protocol", () => {
		const externalApp = {
			...MockWorkspaceApp,
			external: true,
			url: `ftp://example.com?token=${SESSION_TOKEN_PLACEHOLDER}`,
		};
		const href = getAppHref(externalApp, {
			host: "*.apps-host.tld",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			path: "/path-base",
			token: "user-session-token",
		});
		expect(href).toBe(externalApp.url);
	});

	it("returns a path when app doesn't use a subdomain", () => {
		const app = {
			...MockWorkspaceApp,
			subdomain: false,
		};
		const href = getAppHref(app, {
			host: "*.apps-host.tld",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			path: "/path-base",
		});
		expect(href).toBe(
			`/path-base/@${MockWorkspace.owner_name}/test-workspace.a-workspace-agent/apps/${app.slug}/`,
		);
	});

	it("includes the app slug in the URL when app has a command", () => {
		const app = {
			...MockWorkspaceApp,
			command: "ls -la",
		};
		const href = getAppHref(app, {
			host: "*.apps-host.tld",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			path: "",
		});
		expect(href).toBe(
			`/@${MockWorkspace.owner_name}/test-workspace.a-workspace-agent/terminal?app=${app.slug}`,
		);
	});

	it("uses the subdomain when app has a subdomain", () => {
		const app = {
			...MockWorkspaceApp,
			subdomain: true,
			subdomain_name: "hellocoder",
		};
		const href = getAppHref(app, {
			host: "*.apps-host.tld",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			path: "/path-base",
		});
		expect(href).toBe("http://hellocoder.apps-host.tld/");
	});

	it("returns a path when app has a subdomain but no subdomain name", () => {
		const app = {
			...MockWorkspaceApp,
			subdomain: true,
			subdomain_name: undefined,
		};
		const href = getAppHref(app, {
			host: "*.apps-host.tld",
			agent: MockWorkspaceAgent,
			workspace: MockWorkspace,
			path: "/path-base",
		});
		expect(href).toBe(
			`/path-base/@${MockWorkspace.owner_name}/test-workspace.a-workspace-agent/apps/${app.slug}/`,
		);
	});

	it("returns the raw URL without throwing when external app has an invalid URL", () => {
		const externalApp = {
			...MockWorkspaceApp,
			external: true,
			url: "my-repo",
		};
		let href = "";
		expect(() => {
			href = getAppHref(externalApp, {
				host: "*.apps-host.tld",
				path: "/path-base",
				agent: MockWorkspaceAgent,
				workspace: MockWorkspace,
				token: "user-session-token",
			});
		}).not.toThrow();
		expect(href).toBe("my-repo");
	});
});

describe("isSessionTokenDestinationTrusted", () => {
	// cli/open_internal_test.go runs the same cases against `coder open app`.
	it.each(sessionTokenDestinationCases.cases)(
		"$name (trusted: $trusted)",
		({ url, trusted, origin }) => {
			expect(
				isSessionTokenDestinationTrusted(
					url,
					origin ?? sessionTokenDestinationCases.origin,
				),
			).toBe(trusted);
		},
	);

	it("allows links to the current origin", () => {
		const url = `vscode://coder.coder-remote/open?url=${location.origin}&token=${SESSION_TOKEN_PLACEHOLDER}`;
		expect(isSessionTokenDestinationTrusted(url, undefined)).toBe(true);
	});
});

describe("isBareOrigin", () => {
	it.each(["https://coder.example.com", "http://localhost:3000/"])(
		"allows %s",
		(url) => {
			expect(isBareOrigin(url)).toBe(true);
		},
	);

	it.each([
		"https://coder.example.com/@o/w.a/apps/x/",
		"https://attacker.example@coder.example.com",
		"https://coder.example.com/?x=1",
		"https://coder.example.com/#x",
		"https://coder.example.com/.",
		"https://coder.example.com ",
		"not-a-url",
	])("rejects %s", (url) => {
		expect(isBareOrigin(url)).toBe(false);
	});
});

describe("isAppUrlValid", () => {
	it("returns false for an external app with an unparsable URL", () => {
		expect(isAppUrlValid(buildApp({ external: true, url: "my-repo" }))).toBe(
			false,
		);
	});

	it("returns true for an external app with a valid HTTP URL", () => {
		expect(
			isAppUrlValid(buildApp({ external: true, url: "https://example.com" })),
		).toBe(true);
	});

	it("returns true for an external app with a valid custom scheme", () => {
		expect(
			isAppUrlValid(buildApp({ external: true, url: "vscode://open" })),
		).toBe(true);
	});

	it("returns true for non-external apps", () => {
		expect(isAppUrlValid(buildApp({ external: false }))).toBe(true);
	});
});

describe("openAppInNewWindow", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("severs opener and navigates popup to href on success", () => {
		const popup = {
			opener: window,
			location: { href: "" },
		};
		vi.spyOn(window, "open").mockReturnValue(popup as unknown as Window);

		openAppInNewWindow("https://app.example.com");

		expect(popup.opener).toBeNull();
		expect(popup.location.href).toBe("https://app.example.com");
	});

	it("still navigates when nulling opener throws", () => {
		const popup = {
			location: { href: "" },
		};
		Object.defineProperty(popup, "opener", {
			set() {
				throw new Error("Electron restriction");
			},
			get() {
				return window;
			},
		});
		vi.spyOn(window, "open").mockReturnValue(popup as unknown as Window);

		openAppInNewWindow("https://app.example.com");

		expect(popup.location.href).toBe("https://app.example.com");
	});
});

describe("isWorkspaceAppEmbeddable", () => {
	it("returns true for visible path-based apps", () => {
		expect(isWorkspaceAppEmbeddable(buildApp())).toBe(true);
	});

	it("returns false for command apps, hidden apps, and external apps", () => {
		expect(isWorkspaceAppEmbeddable(buildApp({ command: "run-preview" }))).toBe(
			false,
		);
		expect(isWorkspaceAppEmbeddable(buildApp({ hidden: true }))).toBe(false);
		expect(
			isWorkspaceAppEmbeddable(
				buildApp({ external: true, url: "https://example.com" }),
			),
		).toBe(false);
	});
});

describe("isAppBlockedByMissingWildcard", () => {
	it("blocks subdomain apps when no wildcard host is configured", () => {
		const subdomainApp = buildApp({ subdomain: true });

		expect(isAppBlockedByMissingWildcard(subdomainApp, "")).toBe(true);
		expect(isAppBlockedByMissingWildcard(subdomainApp, undefined)).toBe(true);
		expect(
			isAppBlockedByMissingWildcard(subdomainApp, "*.apps.example.com"),
		).toBe(false);
	});

	it("never blocks path-based apps", () => {
		const pathApp = buildApp({ subdomain: false });

		expect(isAppBlockedByMissingWildcard(pathApp, "")).toBe(false);
		expect(isAppBlockedByMissingWildcard(pathApp, undefined)).toBe(false);
	});
});
