import { hydratePartialDiff } from "@pierre/diffs";
import type {
	CodeViewHandle,
	ControlledCodeViewProps,
} from "@pierre/diffs/react";
import { waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { useImperativeHandle } from "react";
import { QueryClient, QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { invalidateChatDiffContents } from "#/api/queries/chats";
import type { DiffStatusRef } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { RemoteDiffPanel } from "./RemoteDiffPanel";

// jsdom's stylesheet parser throws on CodeView's shadow-DOM styles, so
// capture its loader and supply the item lookup used to check freshness.
type MockCodeViewProps = Pick<
	ControlledCodeViewProps<string, undefined>,
	"items" | "options"
> & { ref: React.Ref<Pick<CodeViewHandle<string, undefined>, "getItem">> };
const codeView = vi.hoisted<{ current?: Omit<MockCodeViewProps, "ref"> }>(
	() => ({}),
);
vi.mock("@pierre/diffs/react", () => ({
	CodeView: ({ items, options, ref }: MockCodeViewProps) => {
		useImperativeHandle(
			ref,
			() => ({ getItem: (id) => items.find((item) => item.id === id) }),
			[items],
		);
		codeView.current = { items, options };
		return null;
	},
}));

const chatId = "chat-1";
const initialHeadSha = "0123456789abcdef0123456789abcdef01234567";
const remoteRef: DiffStatusRef = {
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
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	renderComponent(
		<QueryClientProvider client={queryClient}>
			<RemoteDiffPanel
				chatId={chatId}
				isExpanded={false}
				chatInputRef={{ current: null }}
				diffStyle="unified"
				remoteRef={remoteRef}
			/>
		</QueryClientProvider>,
	);
	return queryClient;
};

const waitForRenderedDiff = (path = "a.ts", previousObjectId?: string) =>
	waitFor(() => {
		const view = codeView.current;
		const item = view?.items.find((item) => item.id === path);
		if (
			!view ||
			item?.type !== "diff" ||
			(previousObjectId && item.fileDiff.prevObjectId !== previousObjectId)
		) {
			throw new Error("CodeView has not received a diff");
		}
		return { file: item.fileDiff, loadDiffFiles: view.options?.loadDiffFiles };
	});

describe("RemoteDiffPanel", () => {
	afterEach(() => vi.restoreAllMocks());

	it.each([
		{ status: 413, message: "File is too large to expand." },
		{ status: 422, message: "Files stored in Git LFS cannot be expanded." },
	])(
		"only requests and reports a $status once for a remote revision",
		async ({ status, message }) => {
			const nextHeadSha = "fedcba9876543210fedcba9876543210fedcba98";
			const refreshedDiff = diff.replace("1111111", "3333333");
			const requestedShas: (string | null)[] = [];
			server.use(
				http.get(`/api/v2/chats/${chatId}/diff/file`, ({ request }) => {
					const sha = new URL(request.url).searchParams.get("sha");
					requestedShas.push(sha);
					return sha === nextHeadSha
						? HttpResponse.json({ contents: newContents })
						: HttpResponse.json({ message }, { status });
				}),
			);
			const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
			const queryClient = renderPanel({ headSha: initialHeadSha });
			const { file, loadDiffFiles } = await waitForRenderedDiff();
			if (!loadDiffFiles) throw new Error("CodeView has no context loader");

			for (let click = 0; click < 2; click++) {
				await expect(loadDiffFiles(file)).rejects.toMatchObject({
					response: { status },
				});
			}
			expect(requestedShas).toEqual([initialHeadSha]);
			expect(toastError.mock.calls).toEqual([
				[message, { description: undefined }],
			]);

			server.use(
				http.get(`/api/v2/chats/${chatId}/diff`, () =>
					HttpResponse.json({
						chat_id: chatId,
						diff: refreshedDiff,
						head_sha: nextHeadSha,
					}),
				),
			);
			await invalidateChatDiffContents(queryClient, chatId);
			const refreshed = await waitForRenderedDiff("a.ts", "3333333");
			if (!refreshed.loadDiffFiles)
				throw new Error("CodeView has no context loader");
			await expect(
				refreshed.loadDiffFiles(refreshed.file),
			).resolves.toMatchObject({
				newFile: { contents: newContents },
			});
			expect(requestedShas).toEqual([initialHeadSha, nextHeadSha]);
		},
	);

	it("reports a cached failure if the initial read became obsolete", async () => {
		const failure = { message: "Files stored in Git LFS cannot be expanded." };
		const readStarted = Promise.withResolvers<undefined>();
		const finishRead = Promise.withResolvers<undefined>();
		const readFile = vi.fn(async () => {
			readStarted.resolve(undefined);
			await finishRead.promise;
			return HttpResponse.json(failure, { status: 422 });
		});
		server.use(http.get(`/api/v2/chats/${chatId}/diff/file`, readFile));
		const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
		const queryClient = renderPanel({ headSha: initialHeadSha });
		const initial = await waitForRenderedDiff();
		if (!initial.loadDiffFiles)
			throw new Error("CodeView has no context loader");
		const initialLoad = initial.loadDiffFiles(initial.file);
		await readStarted.promise;

		server.use(
			http.get(`/api/v2/chats/${chatId}/diff`, () =>
				HttpResponse.json({
					chat_id: chatId,
					diff: diff.replace("1111111", "3333333"),
					head_sha: initialHeadSha,
				}),
			),
		);
		await invalidateChatDiffContents(queryClient, chatId);
		const refreshed = await waitForRenderedDiff("a.ts", "3333333");
		if (!refreshed.loadDiffFiles)
			throw new Error("CodeView has no context loader");
		finishRead.resolve(undefined);
		await expect(initialLoad).rejects.toMatchObject({
			response: { status: 422 },
		});
		expect(toastError).not.toHaveBeenCalled();

		await expect(refreshed.loadDiffFiles(refreshed.file)).rejects.toMatchObject(
			{ response: { status: 422 } },
		);
		expect(readFile).toHaveBeenCalledTimes(1);
		expect(toastError.mock.calls).toEqual([
			[failure.message, { description: undefined }],
		]);
	});

	it.each([403, 404, 502])(
		"retries a remote %s after access or service recovers",
		async (status) => {
			let attempts = 0;
			server.use(
				http.get(`/api/v2/chats/${chatId}/diff/file`, () =>
					++attempts === 1
						? HttpResponse.json(
								{ message: "Could not read the file." },
								{ status },
							)
						: HttpResponse.json({ contents: newContents }),
				),
			);
			const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
			renderPanel({ headSha: initialHeadSha });
			const { file, loadDiffFiles } = await waitForRenderedDiff();
			if (!loadDiffFiles) throw new Error("CodeView has no context loader");

			await expect(loadDiffFiles(file)).rejects.toMatchObject({
				response: { status },
			});
			await expect(loadDiffFiles(file)).resolves.toMatchObject({
				newFile: { contents: newContents },
			});
			expect(attempts).toBe(2);
			expect(toastError).toHaveBeenCalledTimes(1);
		},
	);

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
		renderPanel({ headSha: initialHeadSha });

		const { file, loadDiffFiles } = await waitForRenderedDiff();
		const files = await loadDiffFiles?.(file);

		expect(requestedParams).toEqual([
			{
				origin: remoteRef.remote_origin,
				branch: remoteRef.git_branch,
				sha: initialHeadSha,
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
			const queryClient = renderPanel({
				headSha: initialHeadSha,
				patch: diff + secondPatch,
			});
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
				expect(view?.options?.loadDiffFiles).toBeUndefined();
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
