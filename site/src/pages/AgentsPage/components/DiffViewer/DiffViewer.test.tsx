import type {
	CodeViewHandle,
	ControlledCodeViewProps,
} from "@pierre/diffs/react";
import { HttpResponse, http } from "msw";
import { useImperativeHandle, useState } from "react";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { toast } from "#/components/Toaster/toast";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { LocalDiffPanel } from "./LocalDiffPanel";
import { DiffMismatchError } from "./restoreDiffFiles";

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
			() => ({
				getItem: (id) => items.find((item) => item.id === id),
			}),
			[items],
		);
		codeView.current = { items, options };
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

const fileContents = `${"hidden context\n".repeat(19)}line 20\nnew\nline 22\n`;

const chatId = "chat-1";
const repoRoot = "/home/coder/project";
const localFileEndpoint = `/api/v2/chats/${chatId}/diff/local-file`;

const TestLocalDiffPanel = ({ patch }: { patch: string }) => {
	const [queryClient] = useState(createTestQueryClient);
	return (
		<QueryClientProvider client={queryClient}>
			<LocalDiffPanel
				chatId={chatId}
				repo={{ repo_root: repoRoot, branch: "main", unified_diff: patch }}
				isExpanded={false}
				diffStyle="unified"
				chatInputRef={{ current: null }}
			/>
		</QueryClientProvider>
	);
};

function loadFirstDiff() {
	const item = codeView.current?.items[0];
	const loadDiffFiles = codeView.current?.options?.loadDiffFiles;
	if (item?.type !== "diff" || !loadDiffFiles) {
		throw new Error("Expected a diff item with a context loader");
	}
	return loadDiffFiles(item.fileDiff);
}

describe("Local diff context loading", () => {
	afterEach(() => {
		codeView.current = undefined;
		vi.restoreAllMocks();
	});

	it.each([
		{
			name: "verified contents match the hunks only after CRLF conversion",
			response: () =>
				HttpResponse.json({ contents: fileContents.replaceAll("\n", "\r\n") }),
			thrown: DiffMismatchError,
			message: new DiffMismatchError().message,
			description: new DiffMismatchError().detail,
		},
		{
			name: "the server rejects a blob mismatch",
			response: ({ request }: { request: Request }) => {
				if (!new URL(request.url).searchParams.has("object_id")) {
					return HttpResponse.json({ contents: fileContents });
				}
				return HttpResponse.json(
					{
						message: "The file does not match this diff.",
						detail: "Refresh to load the latest changes.",
					},
					{ status: 409 },
				);
			},
			thrown: "status code 409",
			message: "The file does not match this diff.",
			description: "Refresh to load the latest changes.",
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
			renderComponent(<TestLocalDiffPanel patch={patch} />);

			await expect(loadFirstDiff()).rejects.toThrow(thrown);
			expect(toastError).toHaveBeenCalledWith(message, { description });
		},
	);

	it("loads the new revision without toasting for a superseded request", async () => {
		const firstReadStarted = Promise.withResolvers<undefined>();
		const finishFirstRead = Promise.withResolvers<undefined>();
		const context = fileContents.replace("\nnew\n", "\nupdated\n");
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

		const { rerender } = renderComponent(<TestLocalDiffPanel patch={patch} />);
		const oldLoad = loadFirstDiff();
		await firstReadStarted.promise;

		const newerPatch = patch
			.replace("2222222", "3333333")
			.replace("+new", "+updated");
		rerender(<TestLocalDiffPanel patch={newerPatch} />);
		const newLoad = loadFirstDiff();
		finishFirstRead.resolve(undefined);

		await expect(oldLoad).rejects.toThrow(DiffMismatchError);
		await expect(newLoad).resolves.toMatchObject({
			newFile: { name: "a.ts", contents: context },
		});
		expect(toastError).not.toHaveBeenCalled();
		expect(query?.get("repo_root")).toBe(repoRoot);
		expect(query?.get("path")).toBe("a.ts");
		expect(query?.get("object_id")).toBe("3333333");
	});

	it("does not read a local file without a blob ID", async () => {
		const readFile = vi.fn(() => HttpResponse.json({ contents: fileContents }));
		server.use(http.get(localFileEndpoint, readFile));
		const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
		renderComponent(
			<TestLocalDiffPanel patch={patch.replace(/^index .*\n/m, "")} />,
		);

		await expect(loadFirstDiff()).rejects.toThrow("Cannot verify this file");
		expect(readFile).not.toHaveBeenCalled();
		expect(toastError).toHaveBeenCalledWith(
			"Cannot verify this file against the diff.",
			{
				description: "Refresh to load the latest changes.",
			},
		);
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
		const linkPatch = [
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
		].join("\n");
		renderComponent(<TestLocalDiffPanel patch={linkPatch} />);

		const files = await loadFirstDiff();
		expect(files?.oldFile?.contents).toBe("old-target");
		expect(files?.newFile?.contents).toBe("new-target");
		expect(requests).toBe(0);
		expect(toastError).not.toHaveBeenCalled();
	});
});
