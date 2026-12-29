import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
	MockPrimaryWorkspaceProxy,
	MockProxyLatencies,
	MockUserOwner,
	MockWorkspaceProxies,
} from "#/testHelpers/entities";
import { AppearanceProvider } from "#/theme/appearance";
import { includeOrigin, MobileMenu } from "./MobileMenu";

const mockOrigin = "https://example.com";
const mockProxyContextValue = {
	latenciesLoaded: true,
	proxy: {
		preferredPathAppURL: "",
		preferredWildcardHostname: "",
		proxy: MockPrimaryWorkspaceProxy,
	},
	isLoading: false,
	isFetched: true,
	setProxy: vi.fn(),
	clearProxy: vi.fn(),
	refetchProxyLatencies: () => new Date(0),
	proxyLatencies: MockProxyLatencies,
	proxies: MockWorkspaceProxies,
};

afterEach(() => {
	vi.unstubAllGlobals();
});

describe("support link", () => {
	it("should include origin if target starts with '/'", () => {
		vi.stubGlobal("location", { origin: mockOrigin });

		expect(includeOrigin("/test")).toBe(`${mockOrigin}/test`);
		expect(includeOrigin("/path/to/resource")).toBe(
			`${mockOrigin}/path/to/resource`,
		);
	});

	it("selects a workspace proxy from its submenu", async () => {
		const user = userEvent.setup();
		render(
			<MemoryRouter>
				<AppearanceProvider externalImages={{}}>
					<MobileMenu
						proxyContextValue={mockProxyContextValue}
						user={MockUserOwner}
						supportLinks={[]}
						onSignOut={vi.fn()}
						adminPermissions={{}}
					/>
				</AppearanceProvider>
			</MemoryRouter>,
		);

		await user.click(screen.getByRole("button", { name: "Open menu" }));
		const proxySettings = await screen.findByRole("menuitem", {
			name: /workspace proxy settings/i,
		});
		await act(async () => {
			await user.click(proxySettings);
		});

		const proxyOption = await screen.findByRole("menuitem", {
			name: (name) =>
				name.includes("Default") && !name.includes("Workspace proxy settings"),
		});
		await act(async () => {
			await user.click(proxyOption);
		});

		expect(mockProxyContextValue.setProxy).toHaveBeenCalledWith(
			MockPrimaryWorkspaceProxy,
		);
	});

	it("should return the target unchanged if it does not start with '/'", () => {
		expect(includeOrigin(`${mockOrigin}/page`)).toBe(`${mockOrigin}/page`);
		expect(includeOrigin("../relative/path")).toBe("../relative/path");
		expect(includeOrigin("relative/path")).toBe("relative/path");
	});
});
