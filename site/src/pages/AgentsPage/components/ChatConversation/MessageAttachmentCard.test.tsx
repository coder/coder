import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { QueryClientProvider } from "react-query";
import { chatFileTextKey } from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import { MockChatMessage } from "#/testHelpers/chatEntities";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { MessageAttachmentCard } from "./MessageAttachmentCard";
import { getMessageAttachments } from "./messageHelpers";
import { TurnAttachments } from "./TurnAttachments";

const mockAttachmentMessage: TypesGen.ChatMessage = {
	...MockChatMessage,
	role: "assistant",
	content: [
		{
			type: "file",
			media_type: "text/markdown",
			name: "PLAN.md",
			file_id: "plan-file",
		},
		{
			type: "file",
			media_type: "image/png",
			name: "dashboard.png",
			file_id: "dashboard-file",
		},
		{
			type: "file",
			media_type: "text/plain",
			// "Pasted text", base64-encoded.
			data: "UGFzdGVkIHRleHQ=",
		},
	],
};

const renderAttachments = (queryClient = createTestQueryClient()) =>
	renderComponent(
		<QueryClientProvider client={queryClient}>
			{getMessageAttachments([mockAttachmentMessage]).map((attachment) => (
				<MessageAttachmentCard key={attachment.key} attachment={attachment} />
			))}
		</QueryClientProvider>,
	);

const renderTurnAttachments = () =>
	renderComponent(
		<QueryClientProvider client={createTestQueryClient()}>
			<TurnAttachments
				attachments={getMessageAttachments([mockAttachmentMessage])}
			/>
		</QueryClientProvider>,
	);

const recordFileRequests = (respond: () => Response | Promise<Response>) => {
	const requestedFileIds: string[] = [];
	server.use(
		http.get("/api/v2/chats/files/:fileId", ({ params }) => {
			requestedFileIds.push(String(params.fileId));
			return respond();
		}),
	);
	return requestedFileIds;
};

describe("MessageAttachmentCard", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("previews a text file and views it again without requesting it", async () => {
		const user = userEvent.setup();
		const requestedFileIds = recordFileRequests(() =>
			HttpResponse.text("# Plan"),
		);
		renderAttachments();
		const viewButton = screen.getByRole("button", {
			name: "PLAN.md View file",
		});

		await user.click(viewButton);
		await screen.findByRole("dialog", { name: "PLAN.md" });
		await user.keyboard("{Escape}");
		await waitFor(() => expect(viewButton).toHaveFocus());
		await user.click(viewButton);

		await screen.findByRole("dialog", { name: "PLAN.md" });
		expect(requestedFileIds).toEqual(["plan-file"]);
	});

	it("drops a viewed text file's text from the cache once nothing shows it", async () => {
		const user = userEvent.setup();
		const queryClient = createTestQueryClient();
		recordFileRequests(() => HttpResponse.text("# Plan"));
		const { unmount } = renderAttachments(queryClient);
		await user.click(screen.getByRole("button", { name: "PLAN.md View file" }));
		await waitFor(() =>
			expect(queryClient.getQueryData(chatFileTextKey("plan-file"))).toBe(
				"# Plan",
			),
		);

		unmount();

		await waitFor(() =>
			expect(
				queryClient.getQueryData(chatFileTextKey("plan-file")),
			).toBeUndefined(),
		);
	});

	it("previews pasted text without requesting a file", async () => {
		const user = userEvent.setup();
		const requestedFileIds = recordFileRequests(() => HttpResponse.text(""));
		renderAttachments();

		await user.click(
			screen.getByRole("button", { name: "Pasted text View file" }),
		);

		await screen.findByRole("dialog", { name: "Pasted text" });
		expect(requestedFileIds).toEqual([]);
	});

	it("cycles through a turn's previews in both directions and focuses the last viewed card", async () => {
		const user = userEvent.setup();
		const requests = recordFileRequests(() => HttpResponse.text("# Plan"));
		renderTurnAttachments();
		await user.click(screen.getByRole("button", { name: "Attachments (3)" }));
		await user.click(
			screen.getByRole("button", { name: "Pasted text View file" }),
		);
		await user.keyboard("{ArrowLeft}");
		await waitFor(() => expect(requests).toEqual(["plan-file"]));
		await user.keyboard("{ArrowRight}{ArrowRight}");
		// In the same call as an arrow key, Escape would also close the popover:
		// it arrives before the next preview has finished opening.
		await user.keyboard("{Escape}");
		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "dashboard.png View file" }),
			).toHaveFocus(),
		);
	});

	it("skips an expired file when cycling through previews", async () => {
		const user = userEvent.setup();
		recordFileRequests(() => new HttpResponse(null, { status: 404 }));
		renderTurnAttachments();
		await user.click(screen.getByRole("button", { name: "Attachments (3)" }));
		await user.click(screen.getByRole("button", { name: "PLAN.md View file" }));
		await screen.findByRole("button", { name: "PLAN.md Attachment expired" });
		await user.click(
			screen.getByRole("button", { name: "Pasted text View file" }),
		);

		await user.keyboard("{ArrowLeft}");

		expect(screen.getByRole("dialog", { name: "Image preview" })).toHaveFocus();
	});

	it("leaves the arrow keys to a horizontally scrolling part of a preview", async () => {
		const user = userEvent.setup();
		recordFileRequests(() =>
			HttpResponse.text(
				"| Step |\n| --- |\n| [Deploy](https://example.com/deploy) |",
			),
		);
		renderTurnAttachments();
		await user.click(screen.getByRole("button", { name: "Attachments (3)" }));
		await user.click(screen.getByRole("button", { name: "PLAN.md View file" }));
		// jsdom has no layout, so the table is made wider than its box by hand.
		const table = await screen.findByRole("table");
		table.style.overflowX = "auto";
		Object.defineProperty(table, "scrollWidth", { value: 800 });
		Object.defineProperty(table, "clientWidth", { value: 400 });
		const link = screen.getByRole("link", { name: "Deploy" });
		link.focus();

		await user.keyboard("{ArrowRight}");

		expect(link).toHaveFocus();
	});

	it("pans a zoomed-in image with the arrow keys and switches previews again once it fits", async () => {
		const user = userEvent.setup();
		recordFileRequests(() => HttpResponse.text("# Plan"));
		renderTurnAttachments();
		await user.click(screen.getByRole("button", { name: "Attachments (3)" }));
		await user.click(
			screen.getByRole("button", { name: "dashboard.png View file" }),
		);
		const lightbox = await screen.findByRole("dialog", {
			name: "Image preview",
		});

		await user.click(within(lightbox).getByRole("button", { name: "Zoom in" }));
		await user.keyboard("{ArrowRight}");

		expect(screen.getByRole("dialog", { name: "Image preview" })).toBe(
			lightbox,
		);

		await user.keyboard("0{ArrowRight}");

		await screen.findByRole("dialog", { name: "PLAN.md" });
	});

	it("returns focus to an image card once its preview closes", async () => {
		const user = userEvent.setup();
		renderAttachments();
		const viewButton = screen.getByRole("button", {
			name: "dashboard.png View file",
		});

		await user.click(viewButton);
		await screen.findByRole("dialog", { name: "Image preview" });
		await user.keyboard("{Escape}");

		await waitFor(() => expect(viewButton).toHaveFocus());
	});

	it("shares a viewable file from its download link in the installed iOS app", async () => {
		const user = userEvent.setup();
		const share = vi.fn<Navigator["share"]>().mockResolvedValue(undefined);
		vi.stubGlobal("navigator", {
			userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)",
			standalone: true,
			share,
			canShare: () => true,
		});
		const requestedFileIds = recordFileRequests(() =>
			HttpResponse.text("# Plan"),
		);
		renderAttachments();

		await user.click(screen.getByRole("link", { name: "Download PLAN.md" }));

		await waitFor(() => expect(share).toHaveBeenCalledTimes(1));
		expect(requestedFileIds).toEqual(["plan-file"]);
		expect(share.mock.calls[0][0]?.files?.[0].name).toBe("PLAN.md");
	});

	it("focuses the download card that replaces an image whose thumbnail fails", () => {
		renderAttachments();
		const viewButton = screen.getByRole("button", {
			name: "dashboard.png View file",
		});
		viewButton.focus();

		fireEvent.error(within(viewButton).getByRole("img"));

		expect(
			screen.getByRole("link", { name: "Download dashboard.png" }),
		).toHaveFocus();
	});

	it("focuses the download card when an open image's thumbnail fails", async () => {
		const user = userEvent.setup();
		renderAttachments();
		const viewButton = screen.getByRole("button", {
			name: "dashboard.png View file",
		});
		const thumbnail = within(viewButton).getByRole("img");
		await user.click(viewButton);
		await screen.findByRole("dialog", { name: "Image preview" });

		fireEvent.error(thumbnail);

		await waitFor(() =>
			expect(
				screen.getByRole("link", { name: "Download dashboard.png" }),
			).toHaveFocus(),
		);
	});

	it("opens a text file's preview before its text loads", async () => {
		const user = userEvent.setup();
		recordFileRequests(() => new Promise<never>(() => {}));
		renderAttachments();

		await user.click(screen.getByRole("button", { name: "PLAN.md View file" }));

		expect(
			await screen.findByRole("dialog", { name: "PLAN.md" }),
		).toHaveFocus();
	});

	it("keeps focus on a text file's card once its view finds it deleted", async () => {
		const user = userEvent.setup();
		recordFileRequests(() => new HttpResponse(null, { status: 404 }));
		renderAttachments();

		await user.click(screen.getByRole("button", { name: "PLAN.md View file" }));

		expect(
			await screen.findByRole("button", {
				name: "PLAN.md Attachment expired",
			}),
		).toHaveFocus();
	});

	it("does not open a failed text file's preview when its text loads later", async () => {
		const user = userEvent.setup();
		const queryClient = createTestQueryClient();
		recordFileRequests(() => new HttpResponse(null, { status: 500 }));
		renderAttachments(queryClient);
		await user.click(screen.getByRole("button", { name: "PLAN.md View file" }));
		await screen.findByRole("button", {
			name: "PLAN.md Couldn't load preview. Select again to retry.",
		});

		// Another view of the file loads its text.
		act(() => {
			queryClient.setQueryData(chatFileTextKey("plan-file"), "# Plan");
		});

		// An open preview would take focus from the card.
		expect(
			await screen.findByRole("button", { name: "PLAN.md View file" }),
		).toHaveFocus();
	});
});
