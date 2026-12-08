import type {
	CodeViewHandle,
	ControlledCodeViewProps,
} from "@pierre/diffs/react";
import { waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { useImperativeHandle } from "react";
import { QueryClient, QueryClientProvider } from "react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { authorizationKey } from "#/api/queries/authCheck";
import type { AuthorizationRequest } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { generateUUID } from "#/utils/random";
import { LocalDiffPanel } from "./LocalDiffPanel";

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
const allowedWorkspaceId = generateUUID();
const repoRoot = "/home/coder/project";
const localFileEndpoint = `/api/v2/chats/${chatId}/diff/local-file`;

let queryClient: QueryClient;
const TestLocalDiffPanel = ({
	patch,
	workspaceId = allowedWorkspaceId,
}: {
	patch: string;
	workspaceId?: string;
}) => {
	return (
		<QueryClientProvider client={queryClient}>
			<LocalDiffPanel
				chatId={chatId}
				workspaceId={workspaceId}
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

const waitForLoader = () =>
	waitFor(() => expect(codeView.current?.options?.loadDiffFiles).toBeDefined());

describe("Local diff context loading", () => {
	beforeEach(() => {
		queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		server.use(
			http.post<never, AuthorizationRequest>(
				"/api/v2/authcheck",
				async ({ request }) => {
					const { checks } = await request.json();
					const check = checks.canReadFile;
					return HttpResponse.json({
						canReadFile:
							check?.action === "ssh" &&
							check.object.resource_type === "workspace" &&
							check.object.resource_id === allowedWorkspaceId,
					});
				},
			),
		);
	});

	afterEach(() => {
		queryClient.clear();
		codeView.current = undefined;
		vi.restoreAllMocks();
	});

	it("reports a single useful error for a rejected workspace file", async () => {
		const readFile = vi.fn(() =>
			HttpResponse.json(
				{
					message: "File no longer matches the diff.",
					detail: "Refresh and try again.",
				},
				{ status: 412 },
			),
		);
		server.use(http.get(localFileEndpoint, readFile));
		const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
		renderComponent(<TestLocalDiffPanel patch={patch} />);
		await waitForLoader();

		await expect(loadFirstDiff()).rejects.toMatchObject({
			response: { status: 412 },
		});
		expect(readFile).toHaveBeenCalledTimes(1);
		expect(toastError).toHaveBeenCalledExactlyOnceWith(
			"File no longer matches the diff.",
			{
				description: "Refresh and try again.",
			},
		);
	});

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
		await waitForLoader();
		const oldLoad = loadFirstDiff();
		await firstReadStarted.promise;

		const newerPatch = patch
			.replace("2222222", "3333333")
			.replace("+new", "+updated");
		rerender(<TestLocalDiffPanel patch={newerPatch} />);
		const newLoad = loadFirstDiff();
		finishFirstRead.resolve(undefined);

		await expect(oldLoad).rejects.toThrow("The file does not match this diff.");
		await expect(newLoad).resolves.toMatchObject({
			newFile: { name: "a.ts", contents: context },
		});
		expect(toastError).not.toHaveBeenCalled();
		expect(query?.get("repo_root")).toBe(repoRoot);
		expect(query?.get("path")).toBe("a.ts");
		expect(query?.get("object_id")).toBe("3333333");
	});

	it("keeps expansion disabled until the current workspace passes the SSH check", async () => {
		const { rerender } = renderComponent(<TestLocalDiffPanel patch={patch} />);
		await waitForLoader();
		const item = codeView.current?.items[0];
		if (item?.type !== "diff") throw new Error("Expected a diff item");
		// The real renderer hydrates this metadata in place.
		item.fileDiff.additionLines.push("previously loaded context\n");

		const deny = Promise.withResolvers<undefined>();
		server.use(
			http.post(
				"/api/v2/authcheck",
				async () => {
					await deny.promise;
					return HttpResponse.json({ canReadFile: false });
				},
				{ once: true },
			),
		);
		rerender(<TestLocalDiffPanel patch={patch} workspaceId={generateUUID()} />);
		expect(codeView.current?.options?.loadDiffFiles).toBeUndefined();
		deny.resolve(undefined);
		await waitFor(() =>
			expect(
				queryClient.getQueriesData({ queryKey: authorizationKey }),
			).toContainEqual([expect.anything(), { canReadFile: false }]),
		);
		const deniedItem = codeView.current?.items[0];
		if (deniedItem?.type !== "diff") throw new Error("Expected a diff item");
		expect(deniedItem.fileDiff.additionLines).toContain("new\n");
		expect(deniedItem.fileDiff.additionLines).not.toContain(
			"previously loaded context\n",
		);
		expect(codeView.current?.options?.loadDiffFiles).toBeUndefined();
	});

	it("does not read a local file without a blob ID", async () => {
		const readFile = vi.fn(() => HttpResponse.json({ contents: fileContents }));
		server.use(http.get(localFileEndpoint, readFile));
		const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
		renderComponent(
			<TestLocalDiffPanel patch={patch.replace(/^index .*\n/m, "")} />,
		);

		await waitForLoader();
		await expect(loadFirstDiff()).rejects.toThrow("Cannot verify this file");
		expect(readFile).not.toHaveBeenCalled();
		expect(toastError).toHaveBeenCalledWith(
			"Cannot verify this file against the diff.",
			expect.objectContaining({
				description: "Refresh to load the latest changes.",
			}),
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

		await waitForLoader();
		const files = await loadFirstDiff();
		expect(files?.oldFile?.contents).toBe("old-target");
		expect(files?.newFile?.contents).toBe("new-target");
		expect(requests).toBe(0);
		expect(toastError).not.toHaveBeenCalled();
	});
});
