import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { useState } from "react";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { MockNoPermissions, MockUserMember } from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { WorkspacesFilter } from "./WorkspacesFilter";

// Feeds `filter.update` back into the value the way `useFilter` does.
const WorkspacesFilterHarness = ({
	onUpdate,
	initialQuery = "",
}: {
	onUpdate: (query: string) => void;
	initialQuery?: string;
}) => {
	const [query, setQuery] = useState(initialQuery);
	const update: UseFilterResult["update"] = (next) => {
		const nextQuery = typeof next === "string" ? next : "";
		onUpdate(nextQuery);
		setQuery(nextQuery);
	};
	const filter: UseFilterResult = {
		query,
		values: {},
		used: query.length > 0,
		update,
		debounceUpdate: update,
		cancelDebounce: () => {},
	};
	return <WorkspacesFilter filter={filter} error={undefined} />;
};

const renderFilter = (initialQuery = "") => {
	// user-event's synthetic hover events between elements read as leaving
	// the menu, so clicks into the Owner flyout skip them.
	const user = userEvent.setup({ skipHover: true });
	const onUpdate = vi.fn();
	renderWithAuth(
		<WorkspacesFilterHarness onUpdate={onUpdate} initialQuery={initialQuery} />,
	);
	return { user, onUpdate };
};

const openOwnerFlyout = async (user: ReturnType<typeof userEvent.setup>) => {
	await user.click(await screen.findByRole("button", { name: "Filters" }));
	await user.hover(await screen.findByRole("option", { name: "Owner" }));
};

describe("WorkspacesFilter", () => {
	it("emits a status query when Running is picked", async () => {
		const { user, onUpdate } = renderFilter();

		await user.click(await screen.findByRole("button", { name: "Filters" }));
		await user.click(await screen.findByRole("option", { name: /running/i }));

		await waitFor(() =>
			expect(onUpdate).toHaveBeenLastCalledWith("status:running"),
		);
	});

	it.each([
		["a user who can list others", undefined],
		["a user who cannot list others", MockNoPermissions],
	])(
		"replaces your own workspaces with those shared with you for %s",
		async (_, permissions) => {
			if (permissions) {
				server.use(
					http.post("/api/v2/authcheck", () => HttpResponse.json(permissions)),
				);
			}
			const { user, onUpdate } = renderFilter("owner:me");

			await openOwnerFlyout(user);
			await user.click(
				await screen.findByRole("button", { name: "Shared with you" }),
			);

			await waitFor(() =>
				expect(onUpdate).toHaveBeenLastCalledWith("shared_with_user:me"),
			);
		},
	);

	it("replaces workspaces shared with you with another user's", async () => {
		const { user, onUpdate } = renderFilter("shared_with_user:me");

		await openOwnerFlyout(user);
		await user.click(
			await screen.findByRole("button", { name: MockUserMember.username }),
		);

		await waitFor(() =>
			expect(onUpdate).toHaveBeenLastCalledWith(
				`owner:${MockUserMember.username}`,
			),
		);
	});
});
