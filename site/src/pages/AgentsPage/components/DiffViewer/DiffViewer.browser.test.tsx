import "#/index.css";
import { render } from "@testing-library/react";
import { createTwoFilesPatch } from "diff";
import { QueryClient, QueryClientProvider } from "react-query";
import { expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { API } from "#/api/api";
import { DiffsWorkerPoolProvider } from "#/contexts/DiffsWorkerPoolProvider";
import themes from "#/theme";
import { ThemeContextProvider } from "#/theme/context";
import { RemoteDiffPanel } from "./RemoteDiffPanel";

test("one split-view expansion click loads context that can be quoted in chat", async () => {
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
	const mockRemoteRef = {
		remote_origin: "https://github.example.com/acme/project",
		git_branch: "feature",
	};
	const headSha = "0123456789abcdef0123456789abcdef01234567";
	const diff = vi
		.spyOn(API.experimental, "getChatDiffContents")
		.mockResolvedValue({
			chat_id: chatId,
			diff: `diff --git a/a.txt b/a.txt\n${patch}`,
			head_sha: headSha,
		});
	const readFile = vi
		.spyOn(API.experimental, "getChatDiffFile")
		.mockResolvedValue({ contents: newContents });
	const addFileReference = vi.fn();
	const queryClient = new QueryClient();
	const { unmount } = render(
		<ThemeContextProvider theme={themes.light}>
			<QueryClientProvider client={queryClient}>
				<DiffsWorkerPoolProvider>
					<div className="h-dvh">
						<RemoteDiffPanel
							chatId={chatId}
							isExpanded={false}
							diffStyle="split"
							remoteRef={mockRemoteRef}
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
		const expand = page.getByRole("button", {
			name: "Expand context below",
			exact: true,
		});
		await expand.findElement({ timeout: 4000 });
		expect(readFile).not.toHaveBeenCalled();
		await expand.click();
		await expect
			.poll(() => readFile.mock.calls.length, { timeout: 4000 })
			.toBe(1);
		const revealedLine = page.getByText("30", { exact: true }).first();
		await revealedLine.findElement({ timeout: 4000 });
		await revealedLine.click();
		const comment = page.getByPlaceholder("Add a comment...");
		await comment.fill("Quote the newly revealed line");
		await page.getByRole("button", { name: "Add to chat" }).click();

		expect(readFile).toHaveBeenCalledExactlyOnceWith(
			chatId,
			{
				path: "a.txt",
				ref: mockRemoteRef,
				sha: headSha,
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
		diff.mockRestore();
		readFile.mockRestore();
	}
});
