import type {
	CodeViewHandle,
	ControlledCodeViewProps,
	FileDiffMetadata,
} from "@pierre/diffs/react";
import { HttpResponse, http } from "msw";
import { useImperativeHandle, useState } from "react";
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
// stub its loader options and item lookup.
type MockCodeViewProps = Pick<
	ControlledCodeViewProps<string, undefined>,
	"items" | "options"
> & { ref: React.Ref<Pick<CodeViewHandle<string, undefined>, "getItem">> };
const codeViewOptions = vi.hoisted<{ current?: MockCodeViewProps["options"] }>(
	() => ({}),
);
vi.mock("@pierre/diffs/react", () => ({
	CodeView: ({ items, options, ref }: MockCodeViewProps) => {
		useImperativeHandle(
			ref,
			() => ({
				getItem: (id) => items.find((item) => item.id === id),
			}),
			[items],
		);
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
const localFileEndpoint = `/api/v2/chats/${chatId}/diff/local-file`;

const TestDiffViewer = ({
	file,
	version,
}: {
	file: FileDiffMetadata;
	version: number;
}) => {
	const [queryClient] = useState(createTestQueryClient);
	return (
		<QueryClientProvider client={queryClient}>
			<DiffViewer
				parsedFiles={[file]}
				version={version}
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
};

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
			server.use(http.get(localFileEndpoint, response));
			const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
			renderComponent(<TestDiffViewer file={file} version={0} />);

			await expect(
				codeViewOptions.current?.loadDiffFiles?.(file),
			).rejects.toThrow(thrown);
			expect(toastError).toHaveBeenCalledWith(message, { description });
		},
	);

	it("loads the new revision without toasting for a superseded request", async () => {
		const firstReadStarted = Promise.withResolvers<undefined>();
		const finishFirstRead = Promise.withResolvers<undefined>();
		const context = `${"hidden context\n".repeat(19)}line 20\nupdated\nline 22\n`;
		let firstRead = true;
		let query: URLSearchParams | undefined;
		server.use(
			http.get(localFileEndpoint, async ({ request }) => {
				if (firstRead) {
					firstRead = false;
					firstReadStarted.resolve(undefined);
					await finishFirstRead.promise;
					return HttpResponse.json({ contents: "not the patched file\n" });
				}
				query = new URL(request.url).searchParams;
				return HttpResponse.json({ contents: context });
			}),
		);
		const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");

		const { rerender } = renderComponent(
			<TestDiffViewer file={file} version={0} />,
		);
		const oldLoad = codeViewOptions.current?.loadDiffFiles?.(file);
		await firstReadStarted.promise;

		const [newer] = parseDiffString(
			patch.replace("2222222", "3333333").replace("+new", "+updated"),
		);
		rerender(<TestDiffViewer file={newer} version={1} />);
		const newLoad = codeViewOptions.current?.loadDiffFiles?.(newer);
		finishFirstRead.resolve(undefined);

		await expect(oldLoad).rejects.toThrow(DiffMismatchError);
		await expect(newLoad).resolves.toMatchObject({
			newFile: { name: "a.ts", contents: context },
		});
		expect(toastError).not.toHaveBeenCalled();
		expect(query?.get("repo_root")).toBe(repoRoot);
		expect(query?.get("path")).toBe("a.ts");
	});

	it("takes symbolic links from the diff instead of reading them", async () => {
		let requests = 0;
		server.use(
			http.get(localFileEndpoint, () => {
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
		renderComponent(<TestDiffViewer file={link} version={0} />);

		const files = await codeViewOptions.current?.loadDiffFiles?.(link);
		expect(files?.oldFile?.contents).toBe("old-target");
		expect(files?.newFile?.contents).toBe("new-target");
		expect(requests).toBe(0);
		expect(toastError).not.toHaveBeenCalled();
	});
});
