import "#/index.css";
import { render, waitFor } from "@testing-library/react";
import { createTwoFilesPatch } from "diff";
import { QueryClient, QueryClientProvider } from "react-query";
import { expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { API } from "#/api/api";
import { DiffsWorkerPoolProvider } from "#/contexts/DiffsWorkerPoolProvider";
import themes from "#/theme";
import { ThemeContextProvider } from "#/theme/context";
import { generateUUID } from "#/utils/random";
import { LocalDiffPanel } from "./LocalDiffPanel";

test("one local split-view expansion click loads context that can be quoted in chat", async () => {
	const oldContents = Array.from(
		{ length: 130 },
		(_, i) => `Line ${i + 1}\n`,
	).join("");
	const newContents = oldContents
		.replace("Line 2\n", "Changed near the top\n")
		.replace("Line 128\n", "Changed near the bottom\n");
	const patch = createTwoFilesPatch(
		"a/a.txt",
		"b/a.txt",
		oldContents,
		newContents,
	);
	const chatId = "chat-1";
	const workspaceId = generateUUID();
	const repoRoot = "/home/coder/project";
	const objectId = "2222222";
	const permission = vi
		.spyOn(API, "checkAuthorization")
		.mockResolvedValue({ canReadFile: true });
	const readFile = vi
		.spyOn(API.experimental, "getChatDiffLocalFile")
		.mockResolvedValue({ contents: newContents });
	const addFileReference = vi.fn();
	const queryClient = new QueryClient();
	const { container, unmount } = render(
		<ThemeContextProvider theme={themes.light}>
			<QueryClientProvider client={queryClient}>
				<DiffsWorkerPoolProvider>
					<div className="h-dvh">
						<LocalDiffPanel
							chatId={chatId}
							isExpanded={false}
							diffStyle="split"
							workspaceId={workspaceId}
							repo={{
								repo_root: repoRoot,
								branch: "feature",
								unified_diff: `diff --git a/a.txt b/a.txt\nindex 1111111..${objectId} 100644\n${patch}`,
							}}
							chatInputRef={{
								current: {
									addFileReference,
									focus: vi.fn(),
									insertText: vi.fn(),
									setValue: vi.fn(),
									clear: vi.fn(),
									getValue: () => "",
									insertSkill: vi.fn(),
									removeSkills: vi.fn(),
									getEditorState: () => "",
									restoreEditorState: vi.fn(),
									getContentParts: () => [],
								},
							}}
						/>
					</div>
				</DiffsWorkerPoolProvider>
			</QueryClientProvider>
		</ThemeContextProvider>,
	);
	try {
		// Pierre's split layout renders the two directional controls in shadow DOM.
		const expand = await waitFor(
			() => {
				const button = container
					.querySelector("diffs-container")
					?.shadowRoot?.querySelector<HTMLElement>("[data-expand-down]");
				if (!button) throw new Error("Expansion control is not ready");
				return button;
			},
			{ timeout: 4000 },
		);
		expect(readFile).not.toHaveBeenCalled();
		await userEvent.click(expand);
		await expect
			.poll(() => readFile.mock.calls.length, { timeout: 4000 })
			.toBe(1);
		const revealedLine = page.getByText("30", { exact: true }).first();
		await revealedLine.findElement({ timeout: 4000 });
		await revealedLine.click();
		const comment = page.getByPlaceholder("Add a comment...");
		await comment.fill("Quote the newly revealed line");
		await page.getByRole("button", { name: "Add to chat" }).click();

		expect(permission).toHaveBeenCalledExactlyOnceWith({
			checks: {
				canReadFile: {
					object: { resource_type: "workspace", resource_id: workspaceId },
					action: "ssh",
				},
			},
		});
		expect(readFile).toHaveBeenCalledExactlyOnceWith(
			chatId,
			{
				path: "a.txt",
				repoRoot,
				objectId,
			},
			expect.any(AbortSignal),
		);
		expect(addFileReference).toHaveBeenCalledExactlyOnceWith({
			fileName: "a.txt",
			startLine: 30,
			endLine: 30,
			content: "Line 30\n",
		});
	} finally {
		unmount();
		queryClient.clear();
		permission.mockRestore();
		readFile.mockRestore();
	}
});
