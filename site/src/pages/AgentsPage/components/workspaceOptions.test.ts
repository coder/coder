import { describe, expect, it } from "vitest";
import { MockUserOwner, MockWorkspace } from "#/testHelpers/entities";
import { getWorkspaceOptionsWithLinkedWorkspace } from "./workspaceOptions";

describe("getWorkspaceOptionsWithLinkedWorkspace", () => {
	it("includes owned and shared linked workspaces missing from the list", () => {
		const existingWorkspace = {
			...MockWorkspace,
			id: "existing-workspace",
		};
		const ownerWorkspaceOptions = [existingWorkspace];
		const linkedWorkspace = {
			...MockWorkspace,
			id: "linked-workspace",
			owner_id: MockUserOwner.id,
		};

		expect(
			getWorkspaceOptionsWithLinkedWorkspace(
				ownerWorkspaceOptions,
				linkedWorkspace,
			),
		).toEqual([linkedWorkspace, existingWorkspace]);

		const sharedWorkspace = {
			...linkedWorkspace,
			owner_id: "another-user",
		};

		expect(
			getWorkspaceOptionsWithLinkedWorkspace(
				ownerWorkspaceOptions,
				sharedWorkspace,
			),
		).toEqual([sharedWorkspace, existingWorkspace]);
	});
});
