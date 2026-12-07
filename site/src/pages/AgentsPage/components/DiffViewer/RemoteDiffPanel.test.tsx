import type { CodeViewItem, FileDiffContentsLoader } from "@pierre/diffs";
import { waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { QueryClientProvider } from "react-query";
import { describe, expect, it, vi } from "vitest";
import type { ChatDiffContents, DiffStatusRef } from "#/api/typesGenerated";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { RemoteDiffPanel } from "./RemoteDiffPanel";

// jsdom cannot render CodeView's shadow-DOM styles. Capture the renderer inputs
// so the test can request context for the actual file supplied by the panel.
type CapturedView = {
	items: readonly CodeViewItem<string>[];
	options: { loadDiffFiles?: FileDiffContentsLoader };
};
const codeView = vi.hoisted((): { current?: CapturedView } => ({}));
vi.mock("@pierre/diffs/react", () => ({
	CodeView: ({ items, options }: CapturedView) => {
		codeView.current = { items, options };
		return null;
	},
}));

const chatId = "chat-1";
const headSha = "0123456789abcdef0123456789abcdef01234567";
const mockRemoteRef: DiffStatusRef = {
	remote_origin: "https://github.example.com/acme/project",
	git_branch: "feature/expand",
};
const newContents = "line 1\nline 2\nnew\nline 4\n";
const diff = [
	"diff --git a/a.ts b/a.ts",
	"index 1111111..2222222 100644",
	"--- a/a.ts",
	"+++ b/a.ts",
	"@@ -3 +3 @@",
	"-old",
	"+new",
	"",
].join("\n");
const mockChatDiffContents: ChatDiffContents = { chat_id: chatId, diff };
const mockGitHubChatDiffContents: ChatDiffContents = {
	...mockChatDiffContents,
	head_sha: headSha,
};

const renderPanel = (contents: ChatDiffContents) => {
	codeView.current = undefined;
	server.use(
		http.get(`/api/v2/chats/${chatId}/diff`, () => HttpResponse.json(contents)),
	);
	const queryClient = createTestQueryClient();
	renderComponent(
		<QueryClientProvider client={queryClient}>
			<RemoteDiffPanel
				chatId={chatId}
				isExpanded={false}
				chatInputRef={{ current: null }}
				diffStyle="unified"
				remoteRef={mockRemoteRef}
			/>
		</QueryClientProvider>,
	);
};

const waitForRenderedDiff = () =>
	waitFor(() => {
		const view = codeView.current;
		const item = view?.items[0];
		if (!view || item?.type !== "diff") {
			throw new Error("CodeView has not received a diff");
		}
		return { file: item.fileDiff, loadDiffFiles: view.options.loadDiffFiles };
	});

describe("RemoteDiffPanel", () => {
	it("expands context with files read at the diff's head commit", async () => {
		const requestedParams: Record<string, string>[] = [];
		server.use(
			http.get(`/api/v2/chats/${chatId}/diff/file`, ({ request }) => {
				requestedParams.push(
					Object.fromEntries(new URL(request.url).searchParams),
				);
				return HttpResponse.json({ contents: newContents });
			}),
		);
		renderPanel(mockGitHubChatDiffContents);

		const { file, loadDiffFiles } = await waitForRenderedDiff();
		const files = await loadDiffFiles?.(file);

		expect(requestedParams).toEqual([
			{
				origin: mockRemoteRef.remote_origin,
				branch: mockRemoteRef.git_branch,
				sha: headSha,
				path: "a.ts",
			},
		]);
		expect(files).toEqual({
			oldFile: { name: "a.ts", contents: "line 1\nline 2\nold\nline 4\n" },
			newFile: { name: "a.ts", contents: newContents },
		});
	});

	it("does not expand context when the diff has no head commit", async () => {
		renderPanel(mockChatDiffContents);

		const { loadDiffFiles } = await waitForRenderedDiff();

		expect(loadDiffFiles).toBeUndefined();
	});
});
