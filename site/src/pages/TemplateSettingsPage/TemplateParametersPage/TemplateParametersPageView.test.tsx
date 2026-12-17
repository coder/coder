import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as stories from "./TemplateParametersPageView.stories";

const { Example } = composeStories(stories);

describe("TemplateParametersPageView", () => {
	it("prevents a second compatibility change while saving", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const { rerender } = render(
			<Example onChangeClassicParameterFlow={onChange} />,
		);
		const label = /use parameter compatibility mode for workspace builds/i;
		await user.click(screen.getByText(label));
		expect(onChange).toHaveBeenCalledExactlyOnceWith(true);

		rerender(<Example isSaving onChangeClassicParameterFlow={onChange} />);
		await user.click(screen.getByText(label));
		expect(onChange).toHaveBeenCalledTimes(1);
	});
});
