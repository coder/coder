import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { onTestFinished } from "vitest";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { MockBuildInfo, MockUserOwner } from "#/testHelpers/entities";
import { render, waitForLoaderToBeRemoved } from "#/testHelpers/renderHelpers";
import { UserDropdownContent } from "./UserDropdownContent";

const renderUserDropdownContent = (props: {
	onSignOut: () => void;
	profileExtra?: React.ReactNode;
}) => {
	return render(
		<DropdownMenu defaultOpen>
			<DropdownMenuTrigger>Open</DropdownMenuTrigger>
			<DropdownMenuContent>
				<UserDropdownContent
					user={MockUserOwner}
					buildInfo={MockBuildInfo}
					onSignOut={props.onSignOut}
					profileExtra={props.profileExtra}
					supportLinks={[]}
				/>
			</DropdownMenuContent>
		</DropdownMenu>,
	);
};

describe("UserDropdownContent", () => {
	it("has the correct link for the account item", async () => {
		renderUserDropdownContent({ onSignOut: vi.fn() });
		await waitForLoaderToBeRemoved();

		const link = screen.getByText("Account").closest("a");
		if (!link) {
			throw new Error("Anchor tag not found for the account menu item");
		}

		expect(link.getAttribute("href")).toBe("/settings/account");
	});

	it("links macOS users to the Coder Desktop install guide", async () => {
		vi.stubGlobal("navigator", { platform: "MacIntel", maxTouchPoints: 0 });
		onTestFinished(() => {
			vi.unstubAllGlobals();
		});
		renderUserDropdownContent({ onSignOut: vi.fn() });
		await waitForLoaderToBeRemoved();

		expect(
			screen.getByRole("menuitem", { name: "Install Coder Desktop" }),
		).toHaveAttribute("href", "https://coder.com/docs/user-guides/desktop");
	});

	it("announces that the version link opens in a new tab", async () => {
		renderUserDropdownContent({ onSignOut: vi.fn() });
		await waitForLoaderToBeRemoved();

		const link = screen.getByRole("menuitem", {
			name: /opens in new tab/,
		});
		expect(link).toHaveTextContent(MockBuildInfo.version);
		expect(link).toHaveAttribute("target", "_blank");
		expect(link).toHaveAttribute("href", MockBuildInfo.external_url);
	});

	it("keeps focus on the version item when the pointer leaves it", async () => {
		const user = userEvent.setup();
		renderUserDropdownContent({ onSignOut: vi.fn() });
		await waitForLoaderToBeRemoved();

		const item = screen.getByRole("menuitem", { name: /opens in new tab/ });
		await user.hover(item);
		expect(item).toHaveFocus();
		await user.unhover(item);
		expect(item).toHaveFocus();
	});

	it("announces when the deployment ID is copied", async () => {
		const user = userEvent.setup();
		renderUserDropdownContent({ onSignOut: vi.fn() });
		await waitForLoaderToBeRemoved();

		const status = screen.getByRole("status");
		expect(status).toBeEmptyDOMElement();
		expect(screen.getByRole("menu")).not.toContainElement(status);
		await user.click(
			screen.getByRole("menuitem", {
				name: new RegExp(MockBuildInfo.deployment_id),
			}),
		);
		expect(status).toHaveTextContent("Copied");
	});

	it("calls the onSignOut function", async () => {
		const onSignOut = vi.fn();
		renderUserDropdownContent({ onSignOut });
		await waitForLoaderToBeRemoved();
		screen.getByText("Sign out").click();
		expect(onSignOut).toBeCalledTimes(1);
	});

	it("renders the profile extra content when provided", async () => {
		renderUserDropdownContent({
			onSignOut: vi.fn(),
			profileExtra: <div>AI spend - $819 / $1,200 USD</div>,
		});
		await waitForLoaderToBeRemoved();

		expect(
			screen.getByText("AI spend - $819 / $1,200 USD"),
		).toBeInTheDocument();
	});
});
