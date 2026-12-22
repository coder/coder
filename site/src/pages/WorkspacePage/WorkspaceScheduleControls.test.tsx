import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import dayjs from "dayjs";
import { HttpResponse, http } from "msw";
import { useQuery } from "react-query";
import { API } from "#/api/api";
import {
	workspaceByOwnerAndName,
	workspaceByOwnerAndNameKey,
} from "#/api/queries/workspaces";
import type { Workspace } from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import { MockTemplate, MockWorkspace } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { WorkspaceScheduleControls } from "./WorkspaceScheduleControls";

const Wrapper: React.FC = () => {
	const { data: workspace } = useQuery(
		workspaceByOwnerAndName(MockWorkspace.owner_name, MockWorkspace.name),
	);

	if (!workspace) {
		return null;
	}

	return (
		<WorkspaceScheduleControls
			workspace={workspace}
			template={MockTemplate}
			canUpdateSchedule
		/>
	);
};

const BASE_DEADLINE = dayjs().add(3, "hour");

const renderScheduleControls = async (savedDeadline?: string) => {
	let initial = true;
	server.use(
		http.get("/api/v2/users/:username/workspace/:workspaceName", () => {
			const saved = !initial && savedDeadline;
			initial = false;
			return HttpResponse.json({
				...MockWorkspace,
				latest_build: {
					...MockWorkspace.latest_build,
					deadline: saved || BASE_DEADLINE.toISOString(),
					deadline_change: {
						reason: saved ? "user_changed" : "activity",
						changed_at: dayjs().toISOString(),
						changed_by: null,
						sources: [],
					},
				},
			});
		}),
	);
	const { queryClient } = render(<Wrapper />);
	await screen.findByRole("link", { name: "Stop in 3 hours" });
	const queryKey = workspaceByOwnerAndNameKey(
		MockWorkspace.owner_name,
		MockWorkspace.name,
	);
	return () => queryClient.getQueryData<Workspace>(queryKey)?.latest_build;
};

test.each([
	{ hours: 3, name: /add 1 hour to deadline/i },
	{ hours: -2, name: /subtract 1 hour from deadline/i },
])("batches a $hours hour change into one request", async ({ hours, name }) => {
	const user = userEvent.setup();
	const updateDeadlineSpy = vi
		.spyOn(API, "putWorkspaceExtension")
		.mockResolvedValue();

	const expected = BASE_DEADLINE.add(hours, "hour").toISOString();
	const latestBuild = await renderScheduleControls(expected);
	const button = screen.getByRole("button", { name });
	for (let i = 0; i < Math.abs(hours); i++) {
		await user.click(button);
	}
	await waitFor(() =>
		expect(latestBuild()).toMatchObject({
			deadline: expected,
			deadline_change: { reason: "user_changed" },
		}),
	);
	expect(updateDeadlineSpy).toHaveBeenCalledTimes(1);
	const [id, deadline] = updateDeadlineSpy.mock.calls[0];
	expect(id).toBe(MockWorkspace.id);
	expect(deadline.toISOString()).toBe(expected);
});

test("keeps the saved deadline and attribution while an edit is pending", async () => {
	const user = userEvent.setup();
	const save = createDeferred<undefined>();
	const request = vi
		.spyOn(API, "putWorkspaceExtension")
		.mockReturnValue(save.promise);

	const latestBuild = await renderScheduleControls();
	const previous = latestBuild();

	const addButton = screen.getByRole("button", {
		name: /add 1 hour to deadline/i,
	});
	await user.click(addButton);
	expect(latestBuild()).toEqual(previous);
	await waitFor(() => expect(request).toHaveBeenCalledOnce());
	await user.click(addButton);
	expect(addButton).toHaveAttribute("aria-disabled", "true");
	save.reject(new Error("Cannot extend deadline"));
	await screen.findByRole("link", { name: "Stop in 3 hours" });
	expect(request).toHaveBeenCalledOnce();
	expect(request.mock.calls[0][1].toISOString()).toBe(
		BASE_DEADLINE.add(1, "hour").toISOString(),
	);
	expect(latestBuild()).toEqual(previous);
});
