import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import type { ChatProject, ChatProjectSummary } from "#/api/typesGenerated";
import {
	MockChatProject,
	MockChatProjectSummary,
} from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { ProjectCard } from "./ProjectCard";

const renderCard = (
	overrides: Partial<ChatProjectSummary> = {},
	project: ChatProject = MockChatProject,
) => {
	const callbacks = {
		onPin: vi.fn(),
		onUnpin: vi.fn(),
		onEdit: vi.fn(),
		onDelete: vi.fn(),
	};
	renderComponent(
		<MemoryRouter>
			<ProjectCard
				summary={{
					...MockChatProjectSummary,
					...overrides,
					project,
				}}
				to="/agents/projects/chat-project-1"
				pinPending={false}
				{...callbacks}
			/>
		</MemoryRouter>,
	);
	return callbacks;
};

describe("ProjectCard", () => {
	it.each<[string, ChatProject, RegExp]>([
		["a private project", MockChatProject, /Only you$/],
		[
			"a shared project",
			{ ...MockChatProject, member_count: 2, group_count: 1 },
			/2 members, 1 group$/,
		],
	])("describes %s", (_, project, description) => {
		renderCard({}, project);
		expect(
			screen.getByRole("link", { name: MockChatProject.name }),
		).toHaveAccessibleDescription(description);
	});

	it("unpins from the pin button and keeps focus in the card", async () => {
		const user = userEvent.setup();
		const { onUnpin } = renderCard();
		await user.click(
			screen.getByRole("button", { name: `Unpin ${MockChatProject.name}` }),
		);
		expect(onUnpin).toHaveBeenCalledOnce();
		expect(
			screen.getByRole("button", {
				name: `Open project actions for ${MockChatProject.name}`,
			}),
		).toHaveFocus();
	});

	// In a browser, a dialog that opens before the menu has finished closing
	// loses focus to the menu.
	it.each([
		["Edit", "onEdit"],
		["Delete", "onDelete"],
	] as const)("opens %s once the menu has closed", async (item, callback) => {
		vi.useFakeTimers();
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const user = userEvent.setup({ delay: null });
		const callbacks = renderCard();
		const actions = screen.getByRole("button", { name: /^Open project/ });
		await user.click(actions);
		await user.click(screen.getByRole("menuitem", { name: item }));
		expect(callbacks[callback]).not.toHaveBeenCalled();
		act(() => vi.runOnlyPendingTimers());
		expect(callbacks[callback]).toHaveBeenCalledExactlyOnceWith(actions);
		expect(actions).not.toHaveFocus();
	});

	it("pins from the actions menu with the keyboard", async () => {
		const user = userEvent.setup();
		const { onPin } = renderCard({ pinned: false, pin_order: 0 });
		// The link, then the actions button.
		await user.tab();
		await user.tab();
		await user.keyboard("{Enter}");
		await screen.findByRole("menuitem", { name: "Pin" });
		await user.keyboard("{Enter}");
		expect(onPin).toHaveBeenCalledOnce();
	});
});
