import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { API } from "#/api/api";
import type { ChatProjectWithSummary } from "#/api/queries/chatProjects";
import type { ChatProjectSummary } from "#/api/typesGenerated";
import {
	MockChatProject,
	MockChatProjectSummary,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { belowMdViewportMediaQuery } from "#/utils/mobile";
import ProjectsPage from "./ProjectsPage";
import { ProjectsPageView } from "./ProjectsPageView";

vi.mock("../components/AgentPageHeader", () => ({
	AgentPageHeader: () => null,
}));

const summary = (
	name: string,
	overrides: Partial<ChatProjectSummary> = {},
	ownerId = MockUserOwner.id,
): ChatProjectWithSummary => ({
	...MockChatProjectSummary,
	pinned: false,
	pin_order: 0,
	...overrides,
	project_id: name,
	project: { ...MockChatProject, id: name, name, owner_id: ownerId },
});

const mockProjectsApi = (summaries: readonly ChatProjectWithSummary[]) => {
	vi.spyOn(API.experimental, "getChatProjects").mockResolvedValue(
		summaries.map(({ project }) => project),
	);
	return vi
		.spyOn(API.experimental, "getChatProjectSummaries")
		.mockResolvedValue([...summaries]);
};

const cardNames = () =>
	screen.getAllByRole("link").map((link) => link.textContent);

describe("ProjectsPage", () => {
	it("calls the create handler from the mobile New project button", async () => {
		vi.stubGlobal(
			"matchMedia",
			(query: string) =>
				({
					matches: query === belowMdViewportMediaQuery,
					media: query,
					onchange: null,
					addListener: () => {},
					removeListener: () => {},
					addEventListener: () => {},
					removeEventListener: () => {},
					dispatchEvent: () => true,
				}) satisfies MediaQueryList,
		);
		onTestFinished(() => {
			vi.unstubAllGlobals();
		});

		const onCreateProject = vi.fn();
		const user = userEvent.setup();
		render(
			<ProjectsPageView
				tab="yours"
				onTabChange={vi.fn()}
				projects={{ yours: [], shared: [] }}
				error={undefined}
				onRetry={vi.fn()}
				projectLinkSearch=""
				newProjectButtonRef={null}
				onCreateProject={onCreateProject}
				onPin={vi.fn()}
				onUnpin={vi.fn()}
				pendingPinIds={new Set()}
				onEdit={vi.fn()}
				onDelete={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "New project" }));
		expect(onCreateProject).toHaveBeenCalledTimes(1);
	});

	it("orders your projects and lists others' projects under Shared with you", async () => {
		const user = userEvent.setup();
		const earlier = "2026-11-01T00:00:00Z";
		const later = "2026-11-02T00:00:00Z";
		mockProjectsApi([
			summary("zeta"),
			summary("Alpha"),
			summary("theirs", {}, MockUserMember.id),
			summary("older", { last_activity_at: earlier }),
			summary("second pin", { pinned: true, pin_order: 2 }),
			summary("newer", { last_activity_at: later }),
			summary("Tied", { last_activity_at: later }),
			summary("first pin", { pinned: true, pin_order: 1 }),
		]);
		renderWithAuth(<ProjectsPage />);
		await screen.findByRole("link", { name: "zeta" });
		expect(cardNames()).toEqual([
			"first pin",
			"second pin",
			"newer",
			"Tied",
			"older",
			"Alpha",
			"zeta",
		]);
		await user.click(screen.getByRole("tab", { name: "Shared with you" }));
		await waitFor(() => expect(cardNames()).toEqual(["theirs"]));
	});

	it("pins at the end and holds back Pin while each project's pin is pending", async () => {
		const user = userEvent.setup();
		mockProjectsApi([summary("India"), summary("Kilo")]);
		const pin = vi
			.spyOn(API.experimental, "pinChatProject")
			.mockReturnValue(new Promise(() => {}));
		renderWithAuth(<ProjectsPage />);
		const openActions = async (name: string) =>
			user.click(
				await screen.findByRole("button", {
					name: `Open project actions for ${name}`,
				}),
			);

		// Pins run in order, so Kilo's pin waits behind India's.
		for (const name of ["India", "Kilo"]) {
			await openActions(name);
			await user.click(await screen.findByRole("menuitem", { name: "Pin" }));
		}
		await waitFor(() =>
			expect(pin).toHaveBeenCalledWith(
				MockChatProject.organization_id,
				"India",
			),
		);
		await openActions("India");
		await screen.findByRole("menuitem", { name: "Edit" });
		expect(screen.queryByRole("menuitem", { name: "Pin" })).toBeNull();
	});

	it("unpins once when the pin button is double-clicked", async () => {
		const user = userEvent.setup({ delay: null });
		mockProjectsApi([
			summary("Juliet", { pinned: true, pin_order: 1 }),
			summary("Kilo"),
		]);
		const unpin = vi
			.spyOn(API.experimental, "unpinChatProject")
			.mockResolvedValue();
		const pin = vi
			.spyOn(API.experimental, "pinChatProject")
			.mockReturnValue(new Promise(() => {}));
		renderWithAuth(<ProjectsPage />);
		await user.dblClick(
			await screen.findByRole("button", { name: "Unpin Juliet" }),
		);
		// Pin changes run in order, so this pin is sent after any second unpin.
		await user.click(
			screen.getByRole("button", { name: "Open project actions for Kilo" }),
		);
		await user.click(screen.getByRole("menuitem", { name: "Pin" }));
		await waitFor(() => expect(pin).toHaveBeenCalled());
		expect(unpin).toHaveBeenCalledOnce();
	});

	it.each(["Edit", "Delete"])(
		"returns focus to the actions button when %s is cancelled",
		async (item) => {
			const user = userEvent.setup();
			mockProjectsApi([summary("Kilo")]);
			renderWithAuth(<ProjectsPage />);
			const actions = await screen.findByRole("button", {
				name: "Open project actions for Kilo",
			});
			await user.click(actions);
			await user.click(screen.getByRole("menuitem", { name: item }));
			await screen.findByRole("dialog");
			await user.keyboard("{Escape}");
			await waitFor(() => expect(actions).toHaveFocus());
		},
	);

	it("keeps the delete dialog open while deleting, then focuses New project", async () => {
		const user = userEvent.setup();
		mockProjectsApi([summary("Kilo")]);
		let finishDelete = () => {};
		vi.spyOn(API.experimental, "deleteChatProject").mockReturnValue(
			new Promise((resolve) => {
				finishDelete = resolve;
			}),
		);
		renderWithAuth(<ProjectsPage />);
		await user.click(
			await screen.findByRole("button", {
				name: "Open project actions for Kilo",
			}),
		);
		await user.click(screen.getByRole("menuitem", { name: "Delete" }));
		await user.type(
			await screen.findByLabelText("Name of the project to delete"),
			"Kilo",
		);
		await user.click(screen.getByRole("button", { name: "Delete" }));
		await user.keyboard("{Escape}");
		finishDelete();
		await waitFor(() =>
			expect(screen.getByRole("button", { name: "New project" })).toHaveFocus(),
		);
	});

	it("moves focus to New project when Retry is clicked", async () => {
		const user = userEvent.setup();
		mockProjectsApi([summary("Kilo")]).mockRejectedValueOnce(new Error("boom"));
		renderWithAuth(<ProjectsPage />);
		await user.click(await screen.findByRole("button", { name: "Retry" }));
		await waitFor(() =>
			expect(screen.getByRole("button", { name: "New project" })).toHaveFocus(),
		);
	});
});
