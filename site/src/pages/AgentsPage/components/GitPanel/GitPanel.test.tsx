import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import {
	type QueryClient,
	QueryClientProvider,
	QueryObserver,
} from "react-query";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { API } from "#/api/api";
import { chat as chatById, chatDiffContents } from "#/api/queries/chats";
import type {
	ChatDiffContents,
	ChatDiffStatus,
	WorkspaceAgentRepoChanges,
} from "#/api/typesGenerated";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import { ThemeOverride } from "#/contexts/ThemeProvider";
import {
	MockChat,
	MockChatDiffExternalAuth,
	MockChatDiffStatus,
} from "#/testHelpers/chatEntities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import themes, { DEFAULT_THEME } from "#/theme";
import type { ChatMessageInputRef } from "../AgentChatInput";
import { GitPanel } from "./GitPanel";
import { type GitView, type GitViewRequest, viewIdFor } from "./gitViews";

vi.mock("#/hooks/useAuthenticated", async () => {
	const { MockUserOwner } = await import("#/testHelpers/entities");
	return {
		useAuthenticated: () => ({ user: MockUserOwner, permissions: {} }),
	};
});

vi.mock("../DiffViewer/LocalDiffPanel", () => ({
	LocalDiffPanel: () => null,
}));

const mockDiffContents: ChatDiffContents = {
	chat_id: "test-chat",
};

const Wrapper: React.FC<
	React.PropsWithChildren<{ queryClient: QueryClient }>
> = ({ children, queryClient }) => {
	return (
		<QueryClientProvider client={queryClient}>
			<ThemeOverride theme={themes[DEFAULT_THEME]}>
				<TooltipProvider>{children}</TooltipProvider>
			</ThemeOverride>
		</QueryClientProvider>
	);
};

const renderPanel = (props: Partial<React.ComponentProps<typeof GitPanel>>) => {
	const queryClient = createTestQueryClient();
	const view = render(
		<Wrapper queryClient={queryClient}>
			<GitPanel
				chatId="test-chat"
				onRefresh={() => true}
				repositories={new Map()}
				isGitStatusLoading={false}
				everDirty={new Set()}
				chatInputRef={{ current: null }}
				{...props}
			/>
		</Wrapper>,
	);
	const rerenderPanel = (
		next: Partial<React.ComponentProps<typeof GitPanel>>,
	) => {
		view.rerender(
			<Wrapper queryClient={queryClient}>
				<GitPanel
					chatId="test-chat"
					onRefresh={() => true}
					repositories={new Map()}
					isGitStatusLoading={false}
					everDirty={new Set()}
					chatInputRef={{ current: null }}
					{...next}
				/>
			</Wrapper>,
		);
	};
	return { view, rerenderPanel, queryClient };
};

const repoRoot = "/workspace/special-repo";
const commitPrompt = `Commit and push the working changes in ${repoRoot}. If there are unstaged files, commit them too.`;

const repo: WorkspaceAgentRepoChanges = {
	repo_root: repoRoot,
	branch: "feat/example",
	unified_diff: `diff --git a/src/main.ts b/src/main.ts
index abc1234..def5678 100644
--- a/src/main.ts
+++ b/src/main.ts
@@ -1 +1,2 @@
 existing
+added
`,
};

function mockComposer(value = ""): ChatMessageInputRef {
	let current = value;
	return {
		getValue: () => current,
		insertText: vi.fn((text: string) => {
			current += text;
		}),
		setValue: vi.fn(),
		clear: vi.fn(),
		focus: vi.fn(),
		addFileReference: vi.fn(),
		insertSkill: vi.fn(),
		removeSkills: vi.fn(),
		getEditorState: vi.fn(() => ""),
		restoreEditorState: vi.fn(),
		getContentParts: vi.fn(() => []),
	};
}

function renderGitPanel(input: ChatMessageInputRef) {
	renderPanel({
		repositories: new Map([[repoRoot, repo]]),
		chatInputRef: { current: input },
	});
}

describe("GitPanel", () => {
	it("allows refreshing before any git context is known", async () => {
		const user = userEvent.setup();
		const onRefresh = vi.fn(() => true);
		renderPanel({ onRefresh });

		await user.click(screen.getByRole("button", { name: "Refresh" }));

		expect(onRefresh).toHaveBeenCalledTimes(1);
	});

	it.each([
		{ name: "the git watch socket is connected", sent: true },
		{ name: "the git watch socket is down", sent: false },
	])(
		"refetches the chat and its diff contents on refresh when $name",
		async ({ sent }) => {
			const user = userEvent.setup();
			const getChat = vi
				.spyOn(API.experimental, "getChat")
				.mockResolvedValue(MockChat);
			const getChatDiffContents = vi
				.spyOn(API.experimental, "getChatDiffContents")
				.mockResolvedValue(mockDiffContents);
			const { queryClient } = renderPanel({ onRefresh: () => sent });
			// Stand in for the chat page and an open diff panel, so the
			// invalidated queries are refetched.
			new QueryObserver(queryClient, chatById("test-chat")).subscribe(() => {});
			new QueryObserver(queryClient, chatDiffContents("test-chat")).subscribe(
				() => {},
			);
			await waitFor(() => expect(getChat).toHaveBeenCalledTimes(1));
			await waitFor(() => expect(getChatDiffContents).toHaveBeenCalledTimes(1));

			await user.click(screen.getByRole("button", { name: "Refresh" }));

			await waitFor(() => expect(getChat).toHaveBeenCalledTimes(2));
			await waitFor(() => expect(getChatDiffContents).toHaveBeenCalledTimes(2));
		},
	);

	it("inserts a commit prompt for the active repo when Commit is clicked", async () => {
		const user = userEvent.setup();
		const input = mockComposer();
		renderGitPanel(input);

		await user.click(screen.getByRole("button", { name: "Commit" }));

		expect(input.insertText).toHaveBeenCalledWith(commitPrompt);
		expect(input.focus).toHaveBeenCalled();
	});

	it("does not insert the prompt twice for the same repo", async () => {
		const user = userEvent.setup();
		const input = mockComposer();
		renderGitPanel(input);

		const commit = screen.getByRole("button", { name: "Commit" });
		await user.click(commit);
		await user.click(commit);

		expect(input.insertText).toHaveBeenCalledTimes(1);
	});

	it("separates the prompt from existing composer text", async () => {
		const user = userEvent.setup();
		const input = mockComposer("please review");
		renderGitPanel(input);

		await user.click(screen.getByRole("button", { name: "Commit" }));

		expect(input.insertText).toHaveBeenCalledWith(`\n\n${commitPrompt}`);
	});
});

describe("GitPanel per-ref views", () => {
	it("opens the provider login and refetches the diff after it", async () => {
		const user = userEvent.setup();
		const getDiff = vi
			.spyOn(API.experimental, "getChatDiffContents")
			.mockResolvedValueOnce({
				...mockDiffContents,
				external_auth_required: MockChatDiffExternalAuth,
			})
			.mockResolvedValue(mockDiffContents);
		const openWindow = vi.spyOn(window, "open").mockReturnValue(null);
		onTestFinished(() => openWindow.mockRestore());

		const { queryClient } = renderPanel({
			remoteDiffStats: [MockChatDiffStatus],
			primaryDiffStatus: MockChatDiffStatus,
		});
		// Stand in for the chat page, which keeps the chat cached.
		queryClient.setQueryDefaults(chatById("test-chat").queryKey, {
			gcTime: Number.POSITIVE_INFINITY,
		});
		queryClient.setQueryData(chatById("test-chat").queryKey, MockChat);

		await user.click(
			await screen.findByRole("button", { name: "Log in with GitHub" }),
		);
		expect(openWindow).toHaveBeenCalledWith(
			MockChatDiffExternalAuth.authenticate_url,
			"_blank",
			expect.any(String),
		);
		expect(getDiff).toHaveBeenCalledTimes(1);

		window.dispatchEvent(new FocusEvent("focus"));
		await waitFor(() => expect(getDiff).toHaveBeenCalledTimes(2));
		await waitFor(() =>
			expect(
				screen.queryByRole("button", { name: "Log in with GitHub" }),
			).not.toBeInTheDocument(),
		);
	});

	it("fetches and links the selected legacy Gitea PR", async () => {
		const user = userEvent.setup();
		const getDiff = vi
			.spyOn(API.experimental, "getChatDiffContents")
			.mockResolvedValue(mockDiffContents);

		const repoUrl = "https://git.example.com/team/project/src/tag/org/repo";
		const remoteOrigin = `${repoUrl}.git`;
		const mockFirstRef = {
			...MockChatDiffStatus,
			remote_origin: remoteOrigin,
			pull_request_title: "feat: first change",
			git_branch: "feat/first",
			pr_number: undefined,
			url: `${repoUrl}/pulls/23020`,
		};
		const mockPrimaryRef = {
			...MockChatDiffStatus,
			remote_origin: remoteOrigin,
			pull_request_title: "fix: second change",
			git_branch: "fix/second",
			pr_number: 23021,
			url: `${repoUrl}/pulls/23021`,
			pull_request_state: "merged",
		};

		renderPanel({
			remoteDiffStats: [mockFirstRef, mockPrimaryRef],
			primaryDiffStatus: mockPrimaryRef,
		});

		await waitFor(() =>
			expect(getDiff).toHaveBeenCalledWith(
				"test-chat",
				expect.objectContaining({
					remote_origin: remoteOrigin,
					git_branch: "fix/second",
				}),
				expect.any(AbortSignal),
			),
		);

		await user.click(screen.getByRole("button", { name: "Switch git view" }));
		const menu = await screen.findByRole("menu");
		await user.click(within(menu).getByRole("menuitem", { name: /PR #23020/ }));

		await waitFor(() =>
			expect(getDiff).toHaveBeenLastCalledWith(
				"test-chat",
				expect.objectContaining({
					remote_origin: remoteOrigin,
					git_branch: "feat/first",
				}),
				expect.any(AbortSignal),
			),
		);
		expect(screen.getByRole("link", { name: "View PR" })).toHaveAttribute(
			"href",
			mockFirstRef.url,
		);
	});

	it("fetches a branch-only ref's diff even without a PR URL", async () => {
		const getDiff = vi
			.spyOn(API.experimental, "getChatDiffContents")
			.mockResolvedValue(mockDiffContents);

		const mockBranchRef = {
			...MockChatDiffStatus,
			git_branch: "feature/no-pr-yet",
			url: undefined,
			pr_number: undefined,
			pull_request_state: undefined,
			pull_request_title: "",
		};

		renderPanel({
			remoteDiffStats: [mockBranchRef],
			primaryDiffStatus: mockBranchRef,
		});

		await waitFor(() =>
			expect(getDiff).toHaveBeenCalledWith(
				"test-chat",
				expect.objectContaining({
					remote_origin: "https://github.com/coder/coder",
					git_branch: "feature/no-pr-yet",
				}),
				expect.any(AbortSignal),
			),
		);
	});

	it("links a legacy ref's PR from its URL", () => {
		vi.spyOn(API.experimental, "getChatDiffContents").mockResolvedValue(
			mockDiffContents,
		);

		const mockLegacyRef = { ...MockChatDiffStatus, pr_number: undefined };

		renderPanel({
			remoteDiffStats: [mockLegacyRef],
			primaryDiffStatus: mockLegacyRef,
		});

		expect(screen.getByRole("link", { name: "View PR" })).toHaveAttribute(
			"href",
			mockLegacyRef.url,
		);
	});

	it("adopts the first refs when they arrive after mount", async () => {
		const getDiff = vi
			.spyOn(API.experimental, "getChatDiffContents")
			.mockResolvedValue(mockDiffContents);

		const view = renderPanel({ remoteDiffStats: undefined });

		const firstRef = {
			...MockChatDiffStatus,
			pull_request_title: "feat: first change",
			git_branch: "feat/first",
			pr_number: 23020,
			url: "https://github.com/coder/coder/pull/23020",
		};
		const secondRef = {
			...MockChatDiffStatus,
			pull_request_title: "fix: second change",
			git_branch: "fix/second",
			pr_number: 23021,
			url: "https://github.com/coder/coder/pull/23021",
		};
		view.rerenderPanel({
			remoteDiffStats: [firstRef, secondRef],
			primaryDiffStatus: firstRef,
		});

		await waitFor(() =>
			expect(getDiff).toHaveBeenCalledWith(
				"test-chat",
				expect.objectContaining({
					remote_origin: "https://github.com/coder/coder",
					git_branch: "feat/first",
				}),
				expect.any(AbortSignal),
			),
		);
	});

	it("fetches the new primary's diff when a keyless primary is superseded", async () => {
		const getDiff = vi
			.spyOn(API.experimental, "getChatDiffContents")
			.mockResolvedValue(mockDiffContents);

		const legacyKeyless = {
			...MockChatDiffStatus,
			remote_origin: "",
			git_branch: "",
			pull_request_title: "fix: legacy change",
			pr_number: 23020,
			url: "https://github.com/coder/coder/pull/23020",
		};
		const keyedRef = {
			...MockChatDiffStatus,
			pull_request_title: "fix: keyed change",
			git_branch: "fix/keyed",
			pr_number: 23021,
			url: "https://github.com/coder/coder/pull/23021",
		};

		// A chat upgraded from the unkeyed schema starts with the
		// legacy row as its only ref.
		const { rerenderPanel } = renderPanel({
			remoteDiffStats: [legacyKeyless],
			primaryDiffStatus: legacyKeyless,
		});

		// The agent later reports a keyed ref, which becomes the
		// primary. The legacy row keeps its place in the list.
		rerenderPanel({
			remoteDiffStats: [legacyKeyless, keyedRef],
			primaryDiffStatus: keyedRef,
		});

		await waitFor(() =>
			expect(getDiff).toHaveBeenLastCalledWith(
				"test-chat",
				expect.objectContaining({
					remote_origin: "https://github.com/coder/coder",
					git_branch: "fix/keyed",
				}),
				expect.any(AbortSignal),
			),
		);
	});

	it("names the repository when refs span multiple origins", async () => {
		const user = userEvent.setup();
		vi.spyOn(API.experimental, "getChatDiffContents").mockResolvedValue(
			mockDiffContents,
		);

		const mockPrimaryRef = {
			...MockChatDiffStatus,
			pull_request_title: "shared branch",
			git_branch: "feature/shared",
			remote_origin: "https://github.com/coder/coder.git",
			url: undefined,
			pr_number: undefined,
			pull_request_state: undefined,
		};

		renderPanel({
			primaryDiffStatus: mockPrimaryRef,
			remoteDiffStats: [
				mockPrimaryRef,
				{
					...MockChatDiffStatus,
					pull_request_title: "same branch, other repo",
					git_branch: "feature/shared",
					remote_origin: "https://github.com/coder/other-project.git",
					url: undefined,
					pr_number: undefined,
					pull_request_state: undefined,
				},
			],
		});

		await user.click(screen.getByRole("button", { name: "Switch git view" }));
		const menu = await screen.findByRole("menu");

		// Both branches share a name, so the repositories must tell
		// the entries apart.
		const items = within(menu).getAllByRole("menuitem");
		const itemNames = items.map((item) => item.textContent ?? "");
		expect(itemNames).toContain("Branchcoder/coder · feature/shared");
		expect(itemNames).toContain("Branchcoder/other-project · feature/shared");
		expect(new Set(itemNames).size).toBe(itemNames.length);
	});
});

describe("GitPanel view requests", () => {
	const mockFirstRef = {
		...MockChatDiffStatus,
		git_branch: "feat/first",
		pr_number: 23020,
		url: "https://github.com/coder/coder/pull/23020",
	};
	const mockPrimaryRef = {
		...MockChatDiffStatus,
		git_branch: "fix/second",
		pr_number: 23021,
		url: "https://github.com/coder/coder/pull/23021",
	};
	const refs = {
		remoteDiffStats: [mockFirstRef, mockPrimaryRef],
		primaryDiffStatus: mockPrimaryRef,
	};
	const spyOnDiff = () =>
		vi
			.spyOn(API.experimental, "getChatDiffContents")
			.mockResolvedValue(mockDiffContents);
	const expectFetchedRef = (
		getDiff: ReturnType<typeof spyOnDiff>,
		ref: ChatDiffStatus,
	) =>
		waitFor(() =>
			expect(getDiff).toHaveBeenLastCalledWith(
				"test-chat",
				expect.objectContaining({
					remote_origin: ref.remote_origin,
					git_branch: ref.git_branch,
				}),
				expect.any(AbortSignal),
			),
		);

	it("switches a mounted panel to the requested ref", async () => {
		const getDiff = spyOnDiff();
		const { rerenderPanel } = renderPanel(refs);

		rerenderPanel({
			...refs,
			viewRequest: {
				id: 1,
				view: { type: "remote", refId: viewIdFor(mockFirstRef) },
			},
		});

		await expectFetchedRef(getDiff, mockFirstRef);
		expect(screen.getByRole("link", { name: "View PR" })).toHaveAttribute(
			"href",
			mockFirstRef.url,
		);
	});

	it("opens on the requested repo when the request comes before mount", async () => {
		const user = userEvent.setup();
		const input = mockComposer();
		const otherRoot = "/workspace/another-repo";
		renderPanel({
			repositories: new Map([
				[otherRoot, { ...repo, repo_root: otherRoot }],
				[repoRoot, repo],
			]),
			chatInputRef: { current: input },
			viewRequest: { id: 1, view: { type: "local", repoRoot } },
		});

		await user.click(screen.getByRole("button", { name: "Commit" }));

		expect(input.insertText).toHaveBeenCalledWith(commitPrompt);
	});

	it("falls back to the primary ref when the requested ref is gone", async () => {
		const user = userEvent.setup();
		const getDiff = spyOnDiff();
		const { rerenderPanel } = renderPanel(refs);
		await user.click(screen.getByRole("button", { name: "Switch git view" }));
		await user.click(
			within(await screen.findByRole("menu")).getByText("PR #23020"),
		);

		rerenderPanel({
			...refs,
			viewRequest: {
				id: 1,
				view: { type: "remote", refId: "remote:gone:branch" },
			},
		});

		await expectFetchedRef(getDiff, mockPrimaryRef);
		expect(screen.getByRole("link", { name: "View PR" })).toHaveAttribute(
			"href",
			mockPrimaryRef.url,
		);
	});

	it("does not show an applied request again after a remount", async () => {
		const getDiff = spyOnDiff();
		const queryClient = createTestQueryClient();
		const OverviewHarness: React.FC<{ isMounted: boolean }> = ({
			isMounted,
		}) => {
			const [request, setRequest] = useState<GitViewRequest>();
			const [appliedId, setAppliedId] = useState<number>();
			return (
				<Wrapper queryClient={queryClient}>
					<button
						type="button"
						onClick={() => {
							const view: GitView = {
								type: "remote",
								refId: viewIdFor(mockFirstRef),
							};
							setRequest((previous) => ({
								id: (previous?.id ?? 0) + 1,
								view,
							}));
						}}
					>
						Open the first ref
					</button>
					{isMounted && (
						<GitPanel
							chatId="test-chat"
							onRefresh={() => true}
							repositories={new Map()}
							isGitStatusLoading={false}
							everDirty={new Set()}
							chatInputRef={{ current: null }}
							{...refs}
							viewRequest={request?.id !== appliedId ? request : undefined}
							onViewRequestApplied={setAppliedId}
						/>
					)}
				</Wrapper>
			);
		};
		const user = userEvent.setup();
		const { rerender } = render(<OverviewHarness isMounted />);

		await user.click(
			screen.getByRole("button", { name: "Open the first ref" }),
		);
		await expectFetchedRef(getDiff, mockFirstRef);
		expect(screen.getByRole("link", { name: "View PR" })).toHaveAttribute(
			"href",
			mockFirstRef.url,
		);

		rerender(<OverviewHarness isMounted={false} />);
		rerender(<OverviewHarness isMounted />);

		await expectFetchedRef(getDiff, mockPrimaryRef);
		expect(screen.getByRole("link", { name: "View PR" })).toHaveAttribute(
			"href",
			mockPrimaryRef.url,
		);
	});
});
