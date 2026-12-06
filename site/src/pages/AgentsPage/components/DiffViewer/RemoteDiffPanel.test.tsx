import type { FileDiffContentsLoader } from "@pierre/diffs";
import { waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { ChatDiffContents, DiffStatusRef } from "#/api/typesGenerated";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { parseDiffString } from "./parseDiff";
import { RemoteDiffPanel } from "./RemoteDiffPanel";

// jsdom's stylesheet parser throws on CodeView's shadow-DOM styles, so
// capture the options the diff viewer hands to it instead.
type CapturedOptions = { loadDiffFiles?: FileDiffContentsLoader };
const codeViewOptions = vi.hoisted((): { current?: CapturedOptions } => ({}));
vi.mock("@pierre/diffs/react", () => ({
	CodeView: ({ options }: { options: CapturedOptions }) => {
		codeViewOptions.current = options;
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
const [file] = parseDiffString(diff);
const mockChatDiffContents: ChatDiffContents = { chat_id: chatId, diff };
const mockGitHubChatDiffContents: ChatDiffContents = {
	...mockChatDiffContents,
	head_sha: headSha,
};

const renderPanel = (contents: ChatDiffContents) => {
	codeViewOptions.current = undefined;
	vi.spyOn(API.experimental, "getChatDiffContents").mockResolvedValue(contents);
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

const waitForCodeView = () =>
	waitFor(() => {
		if (!codeViewOptions.current) {
			throw new Error("CodeView has not rendered");
		}
		return codeViewOptions.current;
	});

describe("RemoteDiffPanel", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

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

		const options = await waitForCodeView();
		const files = await options.loadDiffFiles?.(file);

		expect(requestedParams).toEqual([
			{
				origin: mockRemoteRef.remote_origin,
				branch: mockRemoteRef.git_branch,
				sha: headSha,
				path: "a.ts",
			},
		]);
		expect(files?.newFile?.contents).toBe(newContents);
	});

	it("does not expand context when the diff has no head commit", async () => {
		renderPanel(mockChatDiffContents);

		const options = await waitForCodeView();

		expect(options.loadDiffFiles).toBeUndefined();
	});
});
