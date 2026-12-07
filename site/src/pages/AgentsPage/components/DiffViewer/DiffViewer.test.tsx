import type { FileDiffContentsLoader, FileDiffMetadata } from "@pierre/diffs";
import { HttpResponse, http } from "msw";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { chatDiffLocalFile } from "#/api/queries/chats";
import { toast } from "#/components/Toaster/toast";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { DiffViewer } from "./DiffViewer";
import { parseDiffString } from "./parseDiff";
import { DiffMismatchError } from "./restoreDiffFiles";

// jsdom's stylesheet parser throws on CodeView's shadow-DOM styles, so
// capture the options DiffViewer hands to it instead.
type CapturedOptions = { loadDiffFiles?: FileDiffContentsLoader };
const codeViewOptions = vi.hoisted(() => ({
	current: undefined as CapturedOptions | undefined,
}));
vi.mock("@pierre/diffs/react", () => ({
	CodeView: ({ options }: { options: CapturedOptions }) => {
		codeViewOptions.current = options;
		return null;
	},
}));

const patch = [
	"diff --git a/a.ts b/a.ts",
	"index 1111111..2222222 100644",
	"--- a/a.ts",
	"+++ b/a.ts",
	"@@ -20,3 +20,3 @@",
	" line 20",
	"-old",
	"+new",
	" line 22",
	"",
].join("\n");
const [file] = parseDiffString(patch);

const chatId = "chat-1";
const repoRoot = "/home/coder/project";

describe("DiffViewer", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it.each([
		{
			name: "the file no longer matches the patch",
			response: () => HttpResponse.json({ contents: "not the patched file\n" }),
			thrown: DiffMismatchError,
			message: new DiffMismatchError().message,
			description: new DiffMismatchError().detail,
		},
		{
			name: "the server cannot read the file",
			response: () =>
				HttpResponse.json(
					{
						message: "File is too large to expand.",
						detail: "Files larger than 1 MiB cannot load hidden context lines.",
					},
					{ status: 413 },
				),
			thrown: "status code 413",
			message: "File is too large to expand.",
			description: "Files larger than 1 MiB cannot load hidden context lines.",
		},
	])(
		"rejects and toasts the reason when $name",
		async ({ response, thrown, message, description }) => {
			let query: URLSearchParams | undefined;
			server.use(
				http.get(`/api/v2/chats/${chatId}/diff/local-file`, ({ request }) => {
					query = new URL(request.url).searchParams;
					return response();
				}),
			);
			const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");

			renderComponent(
				<QueryClientProvider client={createTestQueryClient()}>
					<DiffViewer
						parsedFiles={[file]}
						version={0}
						isExpanded={false}
						diffStyle="unified"
						onLineNumberClick={vi.fn()}
						onLineSelected={vi.fn()}
						onLineSelectionChange={vi.fn()}
						getLineAnnotations={() => []}
						getSelectedLines={() => null}
						getFileQuery={(path, objectId) =>
							chatDiffLocalFile(chatId, repoRoot, path, objectId)
						}
					/>
				</QueryClientProvider>,
			);

			await expect(
				codeViewOptions.current?.loadDiffFiles?.(file),
			).rejects.toThrow(thrown);
			expect(toastError).toHaveBeenCalledWith(message, { description });
			expect(query?.get("repo_root")).toBe(repoRoot);
			expect(query?.get("path")).toBe(file.name);
		},
	);

	it("loads the new revision without toasting for a superseded request", async () => {
		const firstReadStarted = Promise.withResolvers<undefined>();
		const finishFirstRead = Promise.withResolvers<undefined>();
		const context = `${"hidden context\n".repeat(19)}line 20\nnew\nline 22\n`;
		let firstRead = true;
		server.use(
			http.get(`/api/v2/chats/${chatId}/diff/local-file`, async () => {
				if (firstRead) {
					firstRead = false;
					firstReadStarted.resolve(undefined);
					await finishFirstRead.promise;
					return HttpResponse.json({ contents: "not the patched file\n" });
				}
				return HttpResponse.json({ contents: context });
			}),
		);
		const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
		const queryClient = createTestQueryClient();
		const viewer = (parsedFiles: readonly FileDiffMetadata[]) => (
			<QueryClientProvider client={queryClient}>
				<DiffViewer
					parsedFiles={parsedFiles}
					version={0}
					isExpanded={false}
					diffStyle="unified"
					onLineNumberClick={vi.fn()}
					onLineSelected={vi.fn()}
					onLineSelectionChange={vi.fn()}
					getLineAnnotations={() => []}
					getSelectedLines={() => null}
					getFileQuery={(path, objectId) =>
						chatDiffLocalFile(chatId, repoRoot, path, objectId)
					}
				/>
			</QueryClientProvider>
		);

		const { rerender } = renderComponent(viewer([file]));
		const oldLoad = codeViewOptions.current?.loadDiffFiles?.(file);
		await firstReadStarted.promise;

		const [newer] = parseDiffString(patch.replace("2222222", "3333333"));
		rerender(viewer([newer]));
		const newLoad = codeViewOptions.current?.loadDiffFiles?.(newer);
		finishFirstRead.resolve(undefined);

		await expect(oldLoad).rejects.toThrow(DiffMismatchError);
		await expect(newLoad).resolves.toMatchObject({
			newFile: { name: "a.ts", contents: context },
		});
		expect(toastError).not.toHaveBeenCalled();
	});

	it("takes symbolic links from the diff instead of reading them", async () => {
		let requests = 0;
		server.use(
			http.get(`/api/v2/chats/${chatId}/diff/local-file`, () => {
				requests++;
				return HttpResponse.json({ contents: "target\n" });
			}),
		);
		const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
		const [link] = parseDiffString(
			[
				"diff --git a/link b/link",
				"index 1111111..2222222 120000",
				"--- a/link",
				"+++ b/link",
				"@@ -1 +1 @@",
				"-old-target",
				"\\ No newline at end of file",
				"+new-target",
				"\\ No newline at end of file",
				"",
			].join("\n"),
		);
		expect(link.mode).toBe("120000");
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<DiffViewer
					parsedFiles={[link]}
					version={0}
					isExpanded={false}
					diffStyle="unified"
					onLineNumberClick={vi.fn()}
					onLineSelected={vi.fn()}
					onLineSelectionChange={vi.fn()}
					getLineAnnotations={() => []}
					getSelectedLines={() => null}
					getFileQuery={(path, objectId) =>
						chatDiffLocalFile(chatId, repoRoot, path, objectId)
					}
				/>
			</QueryClientProvider>,
		);

		const files = await codeViewOptions.current?.loadDiffFiles?.(link);
		expect(files?.oldFile?.contents).toBe("old-target");
		expect(files?.newFile?.contents).toBe("new-target");
		expect(requests).toBe(0);
		expect(toastError).not.toHaveBeenCalled();
	});
});
