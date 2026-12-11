import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import dayjs from "dayjs";
import { HttpResponse, http } from "msw";
import { useQuery } from "react-query";
import { API } from "#/api/api";
import { workspaceByOwnerAndName } from "#/api/queries/workspaces";
import type { Workspace } from "#/api/typesGenerated";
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

const renderScheduleControls = async () => {
	server.use(
		http.get("/api/v2/users/:username/workspace/:workspaceName", () => {
			return HttpResponse.json({
				...MockWorkspace,
				latest_build: {
					...MockWorkspace.latest_build,
					deadline: BASE_DEADLINE.toISOString(),
				},
			});
		}),
	);
	render(<Wrapper />);
	await screen.findByTestId("schedule-controls");
	expect(screen.getByText("Stop in 3 hours")).toBeInTheDocument();
};

test("add 3 hours to deadline", async () => {
	const user = userEvent.setup();
	const updateDeadlineSpy = vi
		.spyOn(API, "putWorkspaceExtension")
		.mockResolvedValue();

	await renderScheduleControls();

	const addButton = screen.getByRole("button", {
		name: /add 1 hour to deadline/i,
	});
	await user.click(addButton);
	await user.click(addButton);
	await user.click(addButton);
	await screen.findByText(
		`Shutdown time for "test-workspace" updated successfully.`,
	);
	expect(await screen.findByText("Stop in 6 hours")).toBeInTheDocument();

	// Mocks are used here because the 'usedDeadline' is a dayjs object, which
	// can't be directly compared.
	const usedWorkspaceId = updateDeadlineSpy.mock.calls[0][0];
	const usedDeadline = updateDeadlineSpy.mock.calls[0][1];
	expect(usedWorkspaceId).toEqual(MockWorkspace.id);
	expect(usedDeadline.toISOString()).toEqual(
		BASE_DEADLINE.add(3, "hour").toISOString(),
	);
});

test("remove 2 hours to deadline", async () => {
	const user = userEvent.setup();
	const updateDeadlineSpy = vi
		.spyOn(API, "putWorkspaceExtension")
		.mockResolvedValue();

	await renderScheduleControls();

	const subButton = screen.getByRole("button", {
		name: /subtract 1 hour from deadline/i,
	});
	await user.click(subButton);
	await user.click(subButton);
	await screen.findByText(
		`Shutdown time for "test-workspace" updated successfully.`,
	);
	expect(await screen.findByText("Stop in an hour")).toBeInTheDocument();

	// Mocks are used here because the 'usedDeadline' is a dayjs object, which
	// can't be directly compared.
	const usedWorkspaceId = updateDeadlineSpy.mock.calls[0][0];
	const usedDeadline = updateDeadlineSpy.mock.calls[0][1];
	expect(usedWorkspaceId).toEqual(MockWorkspace.id);
	expect(usedDeadline.toISOString()).toEqual(
		BASE_DEADLINE.subtract(2, "hour").toISOString(),
	);
});

test("rollback to previous deadline on error", async () => {
	const user = userEvent.setup();
	const initialScheduleMessage = "Stop in 3 hours";
	vi.spyOn(API, "putWorkspaceExtension").mockRejectedValue({});

	await renderScheduleControls();

	const addButton = screen.getByRole("button", {
		name: /add 1 hour to deadline/i,
	});
	await user.click(addButton);
	await user.click(addButton);
	await user.click(addButton);
	await screen.findByText(
		`Failed to update shutdown time for "test-workspace". Please try again.`,
	);
	// In case of an error, the schedule message should remain unchanged
	expect(screen.getByText(initialScheduleMessage)).toBeInTheDocument();
});

test("request is only sent once when clicking multiple times", async () => {
	const user = userEvent.setup();
	const updateDeadlineSpy = vi
		.spyOn(API, "putWorkspaceExtension")
		.mockResolvedValue();

	await renderScheduleControls();

	const addButton = screen.getByRole("button", {
		name: /add 1 hour to deadline/i,
	});
	await user.click(addButton);
	await user.click(addButton);
	await user.click(addButton);
	await screen.findByText(
		`Shutdown time for "test-workspace" updated successfully.`,
	);
	expect(updateDeadlineSpy).toHaveBeenCalledTimes(1);
});

describe("connected workspace toggle", () => {
	const renderConnectedScheduleControls = (workspace: Workspace) => {
		render(
			<WorkspaceScheduleControls
				workspace={workspace}
				template={MockTemplate}
				canUpdateSchedule
			/>,
		);
	};

	test("toggles autostop controls open and closed for a connected workspace", async () => {
		const user = userEvent.setup();
		renderConnectedScheduleControls({
			...MockWorkspace,
			last_used_at: new Date().toISOString(),
			latest_build: {
				...MockWorkspace.latest_build,
				deadline: dayjs().add(8, "hour").toISOString(),
			},
		});

		expect(screen.queryByRole("link", { name: "Stop in 8 hours" })).toBeNull();

		await user.click(screen.getByRole("button", { name: "Schedule" }));
		await screen.findByRole("link", { name: "Stop in 8 hours" });

		await user.click(screen.getByRole("button", { name: "Schedule" }));
		await waitFor(() =>
			expect(
				screen.queryByRole("link", { name: "Stop in 8 hours" }),
			).toBeNull(),
		);
	});

	test("keeps controls collapsible when connected with a distant max deadline", async () => {
		const user = userEvent.setup();
		renderConnectedScheduleControls({
			...MockWorkspace,
			last_used_at: new Date().toISOString(),
			latest_build: {
				...MockWorkspace.latest_build,
				deadline: dayjs().add(1, "hour").toISOString(),
				max_deadline: dayjs().add(8, "hour").toISOString(),
			},
		});

		expect(screen.queryByRole("link", { name: "Stop in an hour" })).toBeNull();

		await user.click(screen.getByRole("button", { name: "Schedule" }));
		await screen.findByRole("link", { name: "Stop in an hour" });

		await user.click(screen.getByRole("button", { name: "Schedule" }));
		await waitFor(() =>
			expect(
				screen.queryByRole("link", { name: "Stop in an hour" }),
			).toBeNull(),
		);
	});
});
