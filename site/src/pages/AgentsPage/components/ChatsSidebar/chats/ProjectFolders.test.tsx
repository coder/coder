import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useEffect, useRef, useState } from "react";
import { QueryClientProvider } from "react-query";
import { MemoryRouter, useLocation } from "react-router";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { API } from "#/api/api";
import type { ChatProject } from "#/api/typesGenerated";
import {
	MockChatProject,
	MockChatProjectSummary,
	MockDefaultOrganization,
	MockOrganization2,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { hasHighlightComposerState } from "../../../utils/composerHighlight";
import { buildAgentProjectPath } from "../../../utils/navigation";
import { projectsSectionCollapsedStorageKey } from "../../../utils/projectsSectionStorage";
import { ProjectFolders } from "./ProjectFolders";

type ProjectFoldersOptions = {
	readonly error?: unknown;
	readonly currentUserId?: string;
	readonly route?: string;
	readonly withComposer?: boolean;
};

// Stands in for the project page's composer, which takes focus when a New
// chat navigation asks for the highlight.
const ComposerStandIn: React.FC = () => {
	const location = useLocation();
	const inputRef = useRef<HTMLInputElement>(null);
	const highlightKey = hasHighlightComposerState(location.state)
		? location.key
		: undefined;
	useEffect(() => {
		if (highlightKey !== undefined) {
			inputRef.current?.focus();
		}
	}, [highlightKey]);
	return <input ref={inputRef} aria-label="Composer" />;
};

const projectFoldersElement = (
	projects: readonly ChatProject[],
	{
		error,
		currentUserId = MockUserOwner.id,
		route = "/agents",
		withComposer = false,
	}: ProjectFoldersOptions = {},
) => (
	<MemoryRouter initialEntries={[route]}>
		<ProjectFolders
			currentUserId={currentUserId}
			pinnedProjects={projects.map((project) => ({
				...MockChatProjectSummary,
				project_id: project.id,
				project,
			}))}
			organizations={[MockDefaultOrganization]}
			chatsByProjectId={new Map()}
			pinnedChatsByProjectId={new Map()}
			chatListInput={{}}
			showUnreadCounts
			expandedProjectIds={{}}
			onToggle={vi.fn()}
			onOpenProjectDialog={vi.fn()}
			onDelete={vi.fn()}
			emptyMessage="No chats yet"
			isLoading={false}
			error={error}
			isLoadError={false}
			onRetry={vi.fn()}
		/>
		{withComposer && <ComposerStandIn />}
	</MemoryRouter>
);

const renderProjectFolders = (
	projects: readonly ChatProject[],
	options?: ProjectFoldersOptions,
) =>
	render(projectFoldersElement(projects, options), { wrapper: QueryWrapper });

const QueryWrapper: React.FC<React.PropsWithChildren> = ({ children }) => {
	const [queryClient] = useState(createTestQueryClient);
	return (
		<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
	);
};

const collapsedKey = projectsSectionCollapsedStorageKey(MockUserOwner.id);

describe("ProjectFolders", () => {
	beforeEach(() => {
		localStorage.clear();
	});

	it("keeps cached folders usable when a refetch fails", async () => {
		const user = userEvent.setup();
		const onToggle = vi.fn();
		const onRetry = vi.fn();

		render(
			<MemoryRouter>
				<ProjectFolders
					currentUserId={MockUserOwner.id}
					pinnedProjects={[
						{ ...MockChatProjectSummary, project: MockChatProject },
					]}
					organizations={[MockDefaultOrganization]}
					chatsByProjectId={new Map()}
					pinnedChatsByProjectId={new Map()}
					chatListInput={{}}
					showUnreadCounts
					expandedProjectIds={{}}
					onToggle={onToggle}
					onOpenProjectDialog={vi.fn()}
					onDelete={vi.fn()}
					emptyMessage="No chats yet"
					isLoading={false}
					error={new Error("Projects unavailable")}
					isLoadError={false}
					onRetry={onRetry}
				/>
			</MemoryRouter>,
			{ wrapper: QueryWrapper },
		);

		await user.click(
			screen.getByRole("button", { name: `Expand ${MockChatProject.name}` }),
		);
		expect(onToggle).toHaveBeenCalledWith(MockChatProject.id);

		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(onRetry).toHaveBeenCalledTimes(1);
	});

	it("keeps focus on the empty state's button when a refetch fails", async () => {
		const user = userEvent.setup();
		const { rerender } = renderProjectFolders([]);

		await user.tab();
		await user.tab();
		const newProjectButton = screen.getByRole("button", {
			name: "New project",
		});
		expect(newProjectButton).toHaveFocus();

		rerender(
			projectFoldersElement([], { error: new Error("Projects unavailable") }),
		);
		expect(screen.getByRole("button", { name: "New project" })).toHaveFocus();
	});

	it("leaves focus in the composer after New chat on the project's page", async () => {
		// In browsers the navigation commits, and the composer takes focus,
		// before the closing menu's timer returns focus to its button. Fake
		// timers hold that timer so the test can reproduce the order.
		vi.useFakeTimers();
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const user = userEvent.setup({ delay: null });
		renderProjectFolders([MockChatProject], {
			route: buildAgentProjectPath({ projectId: MockChatProject.id }),
			withComposer: true,
		});

		await user.click(
			screen.getByRole("button", {
				name: `Open project actions for ${MockChatProject.name}`,
			}),
		);
		await user.click(screen.getByRole("menuitem", { name: "New chat" }));
		await act(async () => {});
		const composer = screen.getByRole("textbox", { name: "Composer" });
		expect(composer).toHaveFocus();
		act(() => {
			vi.runOnlyPendingTimers();
		});

		expect(composer).toHaveFocus();
	});

	it("unpins a project from its actions menu, reached by keyboard", async () => {
		const user = userEvent.setup();
		const unpin = vi
			.spyOn(API.experimental, "unpinChatProject")
			.mockResolvedValue();
		onTestFinished(() => unpin.mockRestore());
		renderProjectFolders([MockChatProject]);

		act(() => {
			screen.getByRole("link", { name: MockChatProject.name }).focus();
		});
		await user.tab();
		expect(
			screen.getByRole("button", {
				name: `Open project actions for ${MockChatProject.name}`,
			}),
		).toHaveFocus();
		await user.keyboard("{Enter}");
		await user.click(screen.getByRole("menuitem", { name: "Unpin" }));
		expect(unpin).toHaveBeenCalledWith(
			MockChatProject.organization_id,
			MockChatProject.id,
		);
	});

	it("collapses and expands the whole Projects section", async () => {
		const user = userEvent.setup();
		renderProjectFolders([MockChatProject]);

		const sectionToggle = screen.getByRole("button", { name: "Projects" });
		await user.click(sectionToggle);
		expect(sectionToggle).toHaveAttribute("aria-expanded", "false");
		expect(
			screen.queryByRole("link", { name: MockChatProject.name }),
		).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "New project" })).toBeVisible();

		await user.click(sectionToggle);
		expect(sectionToggle).toHaveAttribute("aria-expanded", "true");
		expect(
			screen.getByRole("link", { name: MockChatProject.name }),
		).toBeVisible();
	});

	it("remembers the Projects section collapse state across mounts", async () => {
		const user = userEvent.setup();
		const firstMount = renderProjectFolders([]);

		await user.click(screen.getByRole("button", { name: "Projects" }));
		expect(localStorage.getItem(collapsedKey)).toBe("true");
		firstMount.unmount();

		renderProjectFolders([]);
		await user.click(screen.getByRole("button", { name: "Projects" }));
		expect(localStorage.getItem(collapsedKey)).toBeNull();
	});

	it("keeps the saved collapse state separate per user", async () => {
		const user = userEvent.setup();
		const firstMount = renderProjectFolders([]);
		await user.click(screen.getByRole("button", { name: "Projects" }));
		firstMount.unmount();

		renderProjectFolders([], { currentUserId: MockUserMember.id });
		await user.click(screen.getByRole("button", { name: "Projects" }));
		expect(
			localStorage.getItem(
				projectsSectionCollapsedStorageKey(MockUserMember.id),
			),
		).toBe("true");
	});

	it("names same-named projects by their organization", async () => {
		const user = userEvent.setup();
		const onToggle = vi.fn();
		const otherProject = {
			...MockChatProject,
			id: "chat-project-2",
			organization_id: MockOrganization2.id,
		};

		render(
			<MemoryRouter>
				<ProjectFolders
					currentUserId={MockUserOwner.id}
					pinnedProjects={[
						{ ...MockChatProjectSummary, project: MockChatProject },
						{
							...MockChatProjectSummary,
							project_id: otherProject.id,
							project: otherProject,
						},
					]}
					organizations={[MockDefaultOrganization, MockOrganization2]}
					chatsByProjectId={new Map()}
					pinnedChatsByProjectId={new Map()}
					chatListInput={{}}
					showUnreadCounts
					expandedProjectIds={{}}
					onToggle={onToggle}
					onOpenProjectDialog={vi.fn()}
					onDelete={vi.fn()}
					emptyMessage="No chats yet"
					isLoading={false}
					error={undefined}
					isLoadError={false}
					onRetry={vi.fn()}
				/>
			</MemoryRouter>,
			{ wrapper: QueryWrapper },
		);

		const otherLabel = `${otherProject.name} (${MockOrganization2.display_name})`;
		const defaultLabel = `${MockChatProject.name} (${MockDefaultOrganization.display_name})`;
		expect(screen.getByRole("link", { name: otherLabel })).toBeVisible();
		expect(screen.getByRole("link", { name: defaultLabel })).toBeVisible();
		expect(
			screen.getByRole("button", {
				name: `Open project actions for ${otherLabel}`,
			}),
		).toBeInTheDocument();

		await user.click(
			screen.getByRole("button", { name: `Expand ${otherLabel}` }),
		);
		expect(onToggle).toHaveBeenCalledWith(otherProject.id);
	});
});
