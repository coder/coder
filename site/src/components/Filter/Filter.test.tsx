import {
	screen,
	render as testingLibraryRender,
	waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useSearchParams } from "react-router";
import { mockApiError } from "#/testHelpers/entities";
import { render, renderWithAuth } from "#/testHelpers/renderHelpers";
import { Filter, type UseFilterResult, useFilter } from "./Filter";

const mockFilter: UseFilterResult = {
	query: "",
	values: {},
	used: false,
	update: () => {},
	debounceUpdate: () => {},
	cancelDebounce: () => {},
};

const FilterWithSearchParams: React.FC = () => {
	const [searchParams, setSearchParams] = useSearchParams();
	const filter = useFilter({
		searchParams,
		onSearchParamsChange: setSearchParams,
	});

	return (
		<Filter
			filter={filter}
			isLoading={false}
			optionsSkeleton={null}
			presets={[{ name: "Running", query: "status:running" }]}
		/>
	);
};

describe(Filter.name, () => {
	it("announces that the preset menu docs links open in a new tab", async () => {
		const user = userEvent.setup();
		render(
			<Filter
				filter={mockFilter}
				isLoading={false}
				optionsSkeleton={null}
				presets={[{ name: "All", query: "" }]}
				learnMoreLink="https://docs.example.com/filtering"
				learnMoreLabel2="User status"
				learnMoreLink2="https://docs.example.com/status"
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Filters" }));

		expect(
			await screen.findByRole("menuitem", { name: /^View advanced filtering/ }),
		).toHaveAccessibleName(/^View advanced filtering\s*\(opens in new tab\)$/);
		expect(
			screen.getByRole("menuitem", { name: /^User status/ }),
		).toHaveAccessibleName(/^User status\s*\(opens in new tab\)$/);
	});

	it("announces a validation error that arrives after a refetch and describes the search box with it", () => {
		const detail = 'Query param "resource_type" has invalid value';
		const { rerender } = testingLibraryRender(
			<Filter
				filter={mockFilter}
				isLoading={false}
				optionsSkeleton={null}
				presets={[]}
			/>,
		);
		const status = screen.getByRole("status");

		rerender(
			<Filter
				filter={mockFilter}
				isLoading={false}
				optionsSkeleton={null}
				presets={[]}
				error={mockApiError({
					message: "Invalid query parameters.",
					validations: [{ field: "resource_type", detail }],
				})}
			/>,
		);

		// The live region must be the node that existed before the error.
		expect(screen.getByRole("status")).toBe(status);
		expect(status).toHaveTextContent(detail);
		const searchBox = screen.getByRole("textbox", { name: "Search" });
		expect(searchBox).toBeInvalid();
		expect(searchBox).toHaveAccessibleDescription(detail);
	});

	it("shows a preset picked after clearing the search", async () => {
		const user = userEvent.setup();
		renderWithAuth(<FilterWithSearchParams />, { route: "/?filter=owner:me" });
		const search = await screen.findByRole("textbox", { name: "Search" });

		await user.click(screen.getByRole("button", { name: "Clear search" }));
		expect(search).toHaveValue("");

		await user.click(screen.getByRole("button", { name: "Filters" }));
		await user.click(
			await screen.findByRole("menuitemradio", { name: "Running" }),
		);

		await waitFor(() => expect(search).toHaveValue("status:running"));
	});

	it("applies the typed search when the box loses focus", async () => {
		const user = userEvent.setup();
		const { router } = renderWithAuth(<FilterWithSearchParams />);
		const search = await screen.findByRole("textbox", { name: "Search" });

		await user.type(search, "owner:me");
		await user.tab();

		expect(router.state.location.search).toBe("?filter=owner%3Ame");
	});
});
