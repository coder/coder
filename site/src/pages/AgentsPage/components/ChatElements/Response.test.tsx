import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { render } from "#/testHelpers/renderHelpers";
import { Response } from "./Response";

// jsdom's stylesheet parser throws on the real FileViewer's shadow-DOM styles.
vi.mock("@pierre/diffs/react", () => ({
	File: ({ file }: { file: { contents: string } }) => (
		<pre>{file.contents}</pre>
	),
}));

const chip = { element: <button>chip</button>, text: "chip" };

const sampleFileCode = `package auth

import "errors"

func ValidateToken(token string) error {
	if token == "" {
		return errors.New("token is empty")
	}
	return nil
}`;

describe("Response", () => {
	it("copies a multi-line fenced code block's raw text, without the fence markers or trailing newline", async () => {
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();

		render(<Response>{`\`\`\`go\n${sampleFileCode}\n\`\`\`\n`}</Response>);

		await user.click(await screen.findByRole("button", { name: "Copy code" }));

		expect(writeText).toHaveBeenCalledWith(sampleFileCode);
	});

	it("copies an inline node inside fenced code as its text", async () => {
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();

		render(
			<Response>
				{[
					"```\nopen ",
					{ element: <button>chip</button>, text: "main.go:L1" },
					"\n```",
				]}
			</Response>,
		);

		await user.click(await screen.findByRole("button", { name: "Copy code" }));

		expect(writeText).toHaveBeenCalledWith("open main.go:L1");
	});

	it("ends an autolink at an inline node that touches the URL", async () => {
		render(
			<Response>{["See https://example.com/docs", chip, " now"]}</Response>,
		);

		const link = await screen.findByRole("link");
		expect(link).toHaveAccessibleName("https://example.com/docs");
		expect(link).toHaveAttribute("href", "https://example.com/docs");
	});

	it("never resolves typed delimiters, including character references", async () => {
		render(<Response>{["\uE0000\uE001 &#xE000;0&#57345; ", chip]}</Response>);

		await screen.findByText(/\uFFFD0\uFFFD \uFFFD0\uFFFD/);
		expect(screen.getAllByRole("button", { name: "chip" })).toHaveLength(1);
	});

	it("withholds external markdown images until the viewer clicks the consent placeholder", async () => {
		const user = userEvent.setup();
		// jsdom does not fetch images. Observe the browser load trigger even
		// if an image is removed again before the user can interact.
		const setSource = vi.spyOn(HTMLImageElement.prototype, "src", "set");
		onTestFinished(() => setSource.mockRestore());
		const diagram = "https://diagrams.invalid/image.png";
		const chart = "https://charts.invalid/image.png";
		render(
			<Response>{`![diagram](${diagram})\n\n![chart](${chart})`}</Response>,
		);

		const loadDiagram = await screen.findByRole("button", {
			name: "Load external image from diagrams.invalid",
		});
		expect(setSource).not.toHaveBeenCalledWith(diagram);
		await user.click(loadDiagram);
		expect(setSource).toHaveBeenCalledWith(diagram);
		expect(setSource).not.toHaveBeenCalledWith(chart);

		await user.tab();
		expect(
			screen.getByRole("button", {
				name: "Load external image from charts.invalid",
			}),
		).toHaveFocus();
		await user.keyboard("{Enter}");
		expect(setSource).toHaveBeenCalledWith(chart);
	});
});
