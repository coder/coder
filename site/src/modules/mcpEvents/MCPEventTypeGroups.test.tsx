import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { MCPEventTypeGroups, type MCPEventTypeRow } from "./MCPEventTypeGroups";

const mockStatusChangedRow: MCPEventTypeRow = {
	name: "chat.status_changed",
	group: "Chats",
	description: "A chat changed status.",
	checked: false,
	canTurnOn: true,
};

const mockNotRecordedRow: MCPEventTypeRow = {
	name: "chat.created",
	group: "Chats",
	description: "A chat was created.",
	checked: false,
	canTurnOn: false,
	cannotTurnOnReason: "This organization does not record this event type.",
};

it("turns on only the types of a group that can be turned on", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(
		<MCPEventTypeGroups
			eventTypes={[mockStatusChangedRow, mockNotRecordedRow]}
			busy={false}
			onChange={onChange}
		/>,
	);

	await user.click(screen.getByRole("switch", { name: "Chats" }));
	expect(onChange).toHaveBeenCalledWith({ "chat.status_changed": true });
});

it("turns off every checked type of a group, including one that cannot be turned on again", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(
		<MCPEventTypeGroups
			eventTypes={[
				{ ...mockStatusChangedRow, checked: true },
				{ ...mockNotRecordedRow, checked: true },
			]}
			busy={false}
			onChange={onChange}
		/>,
	);

	await user.click(screen.getByRole("switch", { name: "Chats" }));
	expect(onChange).toHaveBeenCalledWith({
		"chat.status_changed": false,
		"chat.created": false,
	});
});

it("does not turn on a type that cannot be turned on", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(
		<MCPEventTypeGroups
			eventTypes={[mockStatusChangedRow, mockNotRecordedRow]}
			busy={false}
			onChange={onChange}
		/>,
	);

	await user.click(screen.getByRole("switch", { name: "chat.created" }));
	expect(onChange).not.toHaveBeenCalled();
});

it("ignores changes while a change is saved", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(
		<MCPEventTypeGroups
			eventTypes={[mockStatusChangedRow]}
			busy
			onChange={onChange}
		/>,
	);

	await user.click(screen.getByRole("switch", { name: "chat.status_changed" }));
	await user.click(screen.getByRole("switch", { name: "Chats" }));
	expect(onChange).not.toHaveBeenCalled();
});
