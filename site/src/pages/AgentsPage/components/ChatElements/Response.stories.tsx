import { preloadHighlighter } from "@pierre/diffs";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { Response } from "./Response";

const sampleMarkdown = `
## Plan update

I checked the auth flow and found two issues:

1. Missing provider fallback for unknown IDs.
2. Error text was not surfaced in the UI.

See [external auth docs](https://coder.com/docs) for expected behavior.

Inline command example: \`git fetch origin\`.

\`\`\`ts
export const ensureProviderLabel = (provider: string) => {
	return provider.trim() || "Git provider";
};
\`\`\`
`;

const sampleFileMarkdown = `
\`\`\`go
package auth

import "errors"

func ValidateToken(token string) error {
	if token == "" {
		return errors.New("token is empty")
	}
	return nil
}
\`\`\`
`;

const meta: Meta<typeof Response> = {
	title: "pages/AgentsPage/ChatElements/Response",
	component: Response,
	args: {
		children: sampleMarkdown,
	},
	// Without the app's worker pool a cold in-page highlighter loses its
	// first render under StrictMode, so code blocks that mount after the
	// initial story render (such as the Mermaid error fallback) stay
	// blank. Warming the themes first makes that render synchronous.
	loaders: [
		async () => {
			await preloadHighlighter({
				themes: ["github-dark-high-contrast", "github-light"],
				langs: [],
			});
		},
	],
};

export default meta;
type Story = StoryObj<typeof Response>;

export const MarkdownAndLinks: Story = {};

const listsMarkdown = `
Wrapped bullets keep their text aligned:

- A bullet long enough to wrap onto a second line, so the wrapped text should line up with the first word and not with the marker.
- A short bullet.
  - A nested bullet that also runs long enough to wrap onto another line in a narrow column.

1. An ordered item long enough to wrap onto a second line in a narrow column.
2. A short ordered item.

Loose list, with blank lines between items:

- First loose item.

- Second loose item that runs long enough to wrap onto a second line.

  A second paragraph in the same item.

3. An ordered list that starts at three.
4. Its next item.

Workflow:

- [x] A finished task.
- [ ] An open task.
  - [ ] A nested task.
- A plain item in a task list.
`;

export const Lists: Story = {
	args: { children: listsMarkdown },
	decorators: [
		(Story) => (
			<div className="max-w-[420px]">
				<Story />
			</div>
		),
	],
};

export const LiteralListNumbers: Story = {
	args: {
		children: `Steps 2 and 6 were already done, so the rest are:

1. Clone the repository.
3. Install dependencies.
4. Run the migrations.
5. Start the server.
7. Open the dashboard.

A list written as all ones still counts up:

1. First.
1. Second.
1. Third.
`,
	},
};

export const SingleTildes: Story = {
	args: {
		children:
			"Each step takes ~5 min, so 10~15 min total, or 20~30 min on a cold cache. Only ~~double tildes~~ strike text through.",
	},
};

export const TableColumnAlignment: Story = {
	args: {
		children: [
			"| Left | Center | Right |",
			"| :--- | :----: | ----: |",
			"| one | two | three |",
			"| a longer cell | b | c |",
		].join("\n"),
	},
};

export const FencedFileBlock: Story = {
	args: {
		children: sampleFileMarkdown,
	},
	// Focus reveals the hover-only copy button without triggering the
	// copied state, which reverts on a timer.
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByRole("button", { name: "Copy code" });
		await userEvent.tab();
	},
};

const singleLineCodeBlockMarkdown = `
\`\`\`
07c3697 feat: update agent skills
\`\`\`
`;

export const SingleLineFencedBlock: Story = {
	args: {
		children: singleLineCodeBlockMarkdown,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByRole("button", { name: "Copy code" });
		await userEvent.tab();
	},
};

const longLineCodeBlockMarkdown = [
	"```ts",
	'const config = { apiUrl: "https://coder.example.com/api/v2/workspaces", token: "abcdefghijklmnopqrstuvwxyz0123456789_ABCDEFGHIJKLMNOPQRSTUVWXYZ_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", retries: 5 };',
	"```",
	"",
].join("\n");

export const LongLineFencedBlock: Story = {
	args: {
		children: longLineCodeBlockMarkdown,
	},
	play: async ({ canvasElement }) => {
		// The fenced block renders asynchronously inside the FileViewer
		// shadow root, so retry until a horizontally scrollable container
		// exists, then scroll it so the capture shows the scrolled state.
		const scroller = await waitFor(() => {
			const found = [...canvasElement.querySelectorAll<HTMLElement>("*")].find(
				(el) =>
					getComputedStyle(el).overflowX === "auto" &&
					el.scrollWidth > el.clientWidth,
			);
			if (!found) {
				throw new Error("Expected a horizontally scrollable code block.");
			}
			return found;
		});
		scroller.scrollLeft = 200;
	},
};

export const MarkdownAndLinksLight: Story = {
	globals: {
		theme: "light",
	},
};

// Verifies that JSX-like syntax in LLM output is preserved as
// escaped text rather than being swallowed by the HTML pipeline.
const jsxProseMarkdown = `
\`getLineAnnotations\` depends on \`activeCommentBox\` which could shift.

<RemoteDiffPanel
  commentBox={commentBox}
  scrollToFile={scrollTarget}
  onScrollToFileComplete={handleScrollComplete}
/>

The props that might change on every \`RemoteDiffPanel\` re-render:
- \`isLoading\` only during refetch
- \`getLineAnnotations\` only when \`activeCommentBox\` changes
`;

export const JsxInProse: Story = {
	args: {
		children: jsxProseMarkdown,
	},
};

// A 1x1 transparent PNG. Streamdown's sanitize plugin strips data:
// image sources before our img component sees them, so these render
// as nothing: inert, and never a network request.
const dataImagePNG =
	"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==";

const externalImageURL = "https://external-image-host.invalid/image.png";

// Verifies the IP-leak fix for Cure53 CDM-02-006: externally hosted
// markdown images must not be fetched when a chat is rendered. The
// viewer gets a consent placeholder and the <img> element only
// appears after clicking it.
export const ExternalImageConsentGate: Story = {
	args: {
		children: `Before\n\n![diagram](${externalImageURL})\n\nAfter`,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		// The placeholder must render instead of the image.
		const loadButton = await canvas.findByRole("button", {
			name: /load external image from external-image-host\.invalid/i,
		});
		expect(loadButton).toBeInTheDocument();

		// No <img> in the document may point at the external host.
		expect(canvasElement.querySelector("img")).toBeNull();

		// Clicking the placeholder opts in and renders the image.
		await userEvent.click(loadButton);
		await waitFor(() => {
			const img = canvasElement.querySelector("img");
			expect(img).not.toBeNull();
			expect(img?.getAttribute("src")).toBe(externalImageURL);
		});
	},
};

// data: image sources are stripped by the sanitize plugin, so they
// render as nothing: no <img>, no consent gate, no request.
export const DataImageStrippedBySanitizer: Story = {
	args: {
		children: `Before\n\n![inline](${dataImagePNG})\n\nAfter`,
	},
};

// Deployment-relative images (for example emoji or uploaded icons)
// are same-origin, so they render immediately without a consent gate.
export const RelativeImageRendersImmediately: Story = {
	args: {
		children: "![emoji](/emojis/1f4bb.png)",
	},
};

// Verifies that streaming mode closes incomplete inline markdown via
// remend so the user never sees raw syntax during the reveal animation.
export const StreamingInlineMarkdown: Story = {
	args: {
		children: "This is **bold text that has not been close",
		streaming: true,
	},
};

// The streaming external-image consent gate: the placeholder renders
// instead of an <img>, so no external request fires mid-stream.
export const StreamingExternalImageConsentGate: Story = {
	args: {
		children: `![diagram](${externalImageURL})`,
		streaming: true,
	},
};

// Verifies that an incomplete fenced code block in streaming mode
// renders as code rather than showing raw backticks.
export const StreamingCodeFence: Story = {
	args: {
		children: "```ts\nconst x = 1",
		streaming: true,
	},
};

const mermaidFlowchart = [
	"```mermaid",
	"flowchart TB",
	'  subgraph Leadership["Product leadership"]',
	"    BP[VP Product<br/>strategy, themes, PRD sign-off]",
	"    BG[Staff PM<br/>owns PDLC, roadmap health]",
	"    BP --> BG",
	"  end",
	'  subgraph Pods["Thematic pods"]',
	"    direction LR",
	'    A["Coder Agents"]',
	'    B["AI Governance"]',
	'    C["Enterprise Experience"]',
	"  end",
	'  subgraph Linear["Linear teams"]',
	"    L1[CODAGT]; L2[AIGOV]; L3[ENT]",
	"  end",
	"  Leadership --> Pods",
	"  A --> L1; B --> L2; C --> L3",
	"```",
	"",
].join("\n");

const mermaidSequence = [
	"The agent talks to the workspace like this:",
	"",
	"```mermaid",
	"sequenceDiagram",
	"  participant U as User",
	"  participant C as coderd",
	"  participant W as Workspace agent",
	"  U->>C: POST /api/v2/chats",
	"  C->>W: Start task",
	"  W-->>C: Stream tool output",
	"  C-->>U: Render response",
	"```",
	"",
	"Each hop is authenticated separately.",
].join("\n");

const waitForDiagram = (canvasElement: HTMLElement) =>
	within(canvasElement).findByRole(
		"button",
		{ name: "View diagram full size" },
		{ timeout: 10_000 },
	);

// Mermaid renders asynchronously after its chunk loads, so these
// stories wait for the rendered diagram before the capture.
export const MermaidFlowchart: Story = {
	args: {
		children: mermaidFlowchart,
	},
	play: async ({ canvasElement }) => {
		await waitForDiagram(canvasElement);
	},
};

export const MermaidFlowchartLight: Story = {
	args: {
		children: mermaidFlowchart,
	},
	globals: {
		theme: "light",
	},
	play: async ({ canvasElement }) => {
		await waitForDiagram(canvasElement);
	},
};

export const MermaidSequenceInProse: Story = {
	args: {
		children: mermaidSequence,
	},
	play: async ({ canvasElement }) => {
		await waitForDiagram(canvasElement);
	},
};

// Clicking a rendered diagram opens it at natural size in a lightbox,
// the same affordance chat images have.
export const MermaidLightbox: Story = {
	args: {
		children: mermaidFlowchart,
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(await waitForDiagram(canvasElement));
		await within(document.body).findByRole("dialog", {
			name: "Diagram preview",
		});
	},
};

// A parse error shows the Mermaid message and keeps the source
// visible as a regular code block underneath.
export const MermaidSyntaxError: Story = {
	args: {
		children: [
			"```mermaid",
			'flowchart TBsubgraph Leadership["Product leadership"]',
			"  BP --> BG",
			"end",
			"```",
		].join("\n"),
	},
	play: async ({ canvasElement }) => {
		await within(canvasElement).findByRole("alert", {}, { timeout: 10_000 });
		await userEvent.tab();
	},
};

// While the fence is still open the diagram is not rendered, so the
// viewer sees a stable placeholder instead of a stream of parse
// errors from half-written source.
export const StreamingMermaidFence: Story = {
	args: {
		children: "```mermaid\nflowchart LR\n  A[Start] --> B[Sec",
		streaming: true,
	},
};

export const LongFormReadability: Story = {
	args: {
		children: [
			"# Chat typography overview",
			"",
			"When reading a multi-paragraph agent explanation, cramped leading and flat block gaps make every heading, paragraph, and list run into a single wall of text. Generous line height gives the eye a clear path back to the start of each line without losing track across a wide column.",
			"",
			"A second paragraph should sit cleanly apart from the first rather than looking like a soft line wrap. Inline tokens like `leading-6`, `markdownRootClassName`, and links such as [documentation](https://docs.example.com) should sit comfortably inside the line without crowding the row above or below.",
			"",
			"## Section hierarchy",
			"",
			"Headings need more space above than below so they bind visually to the content they introduce instead of floating halfway between two sections.",
			"",
			"### Key adjustments",
			"",
			"- **Line height**: Set body prose to `leading-6` so wrapped lines breathe across the full `max-w-3xl` reading measure.",
			"- **Paragraph and block spacing**: Separate adjacent blocks clearly, including multi-paragraph list items:",
			"",
			"  Second paragraph inside a list item stays grouped with its bullet while remaining distinct from the next item.",
			"- **Nested lists**:",
			"  - Keep nested bullets aligned cleanly beneath their parent text.",
			"  - Preserve comfortable rhythm without double-spacing nested blocks.",
			"",
			"### Code and tabular data",
			"",
			"Fenced code blocks and tables keep their own compact line height so technical output stays dense and scannable:",
			"",
			"```ts",
			"export const formatDuration = (ms: number): string => {",
			"\tif (ms < 1000) {",
			"\t\treturn `${ms}ms`;",
			"\t}",
			"\treturn `${(ms / 1000).toFixed(1)}s`;",
			"};",
			"```",
			"",
			"| Element | Role | Notes |",
			"| :--- | :--- | :--- |",
			"| Body prose | Primary reading flow | Generous leading and clear paragraph breaks |",
			"| Headings | Structural landmarks | Stronger top separation than bottom |",
			"| Code blocks | Dense reference | Independent compact monospace rhythm |",
			"",
			"> Blockquotes inherit the body reading rhythm while staying visually separated from surrounding paragraphs.",
			">",
			"> A second paragraph inside a blockquote stays balanced against the left accent bar.",
			"",
			"---",
			"",
			"#### Minor heading",
			"",
			"1. Verify wrapped lines in paragraphs and lists.",
			"2. Confirm code blocks and tables stay compact.",
			"3. Check both dark and light themes.",
		].join("\n"),
	},
	decorators: [
		(Story) => (
			<div className="mx-auto max-w-3xl px-4 py-6">
				<Story />
			</div>
		),
	],
};

export const LongFormReadabilityLight: Story = {
	...LongFormReadability,
	globals: {
		theme: "light",
	},
};

const sectionedResponseMarkdown = [
	"### Release and backport strategy",
	"",
	"- **On `main`:** Ship layer 1 and layer 2",
	"- **Backports (supported release branches):**",
	"  - **Layer 1** applies to any release branch that includes #26204 (`EffectiveHost`), since variant 3 affects deployments without previews",
	"  - **Layer 2A** can be backported cleanly to any branch with `open-preview`",
	"- **Future minor release:** flip `--proxy-forwarded-host-mode` default from `auto` to `never`",
	"",
	"### Structural follow-up",
	"",
	"The underlying amplifier is the wildcard-domain cookie (`coder_subdomain_app_session_token`), which browsers send to every subdomain app, so `auto`, `never`, and `always` all need coverage.",
].join("\n");

export const SectionedResponse: Story = {
	args: { children: sectionedResponseMarkdown },
	decorators: [
		(Story) => (
			<div className="max-w-2xl">
				<Story />
			</div>
		),
	],
};

export const SectionedResponseLight: Story = {
	...SectionedResponse,
	globals: {
		theme: "light",
	},
};
