import {
	type CodeViewItem,
	type FileDiffContentsLoader,
	hydratePartialDiff,
} from "@pierre/diffs";
import { waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { QueryClientProvider } from "react-query";
import { describe, expect, it, vi } from "vitest";
import { invalidateChatDiffContents } from "#/api/queries/chats";
import type { DiffStatusRef } from "#/api/typesGenerated";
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
const renderPanel = ({
	headSha,
	patch = diff,
}: {
	headSha?: string;
	patch?: string;
} = {}) => {
	codeView.current = undefined;
	server.use(
		http.get(`/api/v2/chats/${chatId}/diff`, () =>
			HttpResponse.json({ chat_id: chatId, diff: patch, head_sha: headSha }),
		),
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
	return queryClient;
};

const waitForRenderedDiff = (path = "a.ts") =>
	waitFor(() => {
		const view = codeView.current;
		const item = view?.items.find((item) => item.id === path);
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
		renderPanel({ headSha });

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

	it.each([
		{ patchRefresh: "the same patch", unverifiedObjectId: "3333333" },
		{ patchRefresh: "a changed patch", unverifiedObjectId: "4444444" },
	])(
		"retains unchanged context until the head SHA is lost with $patchRefresh",
		async ({ unverifiedObjectId }) => {
			server.use(
				http.get(`/api/v2/chats/${chatId}/diff/file`, () =>
					HttpResponse.json({ contents: newContents }),
				),
			);
			const secondPatch = diff.replaceAll("a.ts", "b.ts");
			const queryClient = renderPanel({ headSha, patch: diff + secondPatch });
			for (const path of ["a.ts", "b.ts"]) {
				const { file, loadDiffFiles } = await waitForRenderedDiff(path);
				if (!loadDiffFiles) throw new Error("CodeView has no context loader");
				hydratePartialDiff("merge", file, await loadDiffFiles(file));
			}

			const refreshedPatch = diff + secondPatch.replace("2222222", "3333333");
			server.use(
				http.get(`/api/v2/chats/${chatId}/diff`, () =>
					HttpResponse.json({
						chat_id: chatId,
						diff: refreshedPatch,
						head_sha: "fedcba9876543210fedcba9876543210fedcba98",
					}),
				),
			);
			await invalidateChatDiffContents(queryClient, chatId);

			await waitFor(() => {
				const files = codeView.current?.items.flatMap((item) =>
					item.type === "diff" ? [item.fileDiff] : [],
				);
				expect(files?.find((file) => file.name === "b.ts")).toMatchObject({
					newObjectId: "3333333",
					additionLines: ["new\n"],
				});
				expect(
					files?.find((file) => file.name === "a.ts")?.additionLines,
				).toContain("line 1\n");
			});

			server.use(
				http.get(`/api/v2/chats/${chatId}/diff`, () =>
					HttpResponse.json({
						chat_id: chatId,
						diff: diff + secondPatch.replace("2222222", unverifiedObjectId),
					}),
				),
			);
			await invalidateChatDiffContents(queryClient, chatId);

			await waitFor(() => {
				const view = codeView.current;
				expect(view?.options.loadDiffFiles).toBeUndefined();
				const files = view?.items.flatMap((item) =>
					item.type === "diff" ? [item.fileDiff] : [],
				);
				expect(files?.find((file) => file.name === "a.ts")).toMatchObject({
					additionLines: ["new\n"],
					deletionLines: ["old\n"],
				});
				expect(files?.find((file) => file.name === "b.ts")).toMatchObject({
					newObjectId: unverifiedObjectId,
					additionLines: ["new\n"],
				});
			});
		},
	);

	it("does not expand context when the diff has no head commit", async () => {
		renderPanel();

		const { loadDiffFiles } = await waitForRenderedDiff();

		expect(loadDiffFiles).toBeUndefined();
	});
});
