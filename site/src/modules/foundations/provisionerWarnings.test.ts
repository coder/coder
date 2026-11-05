import type { ProvisionerDaemon } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationProvisioner,
	MockProvisioner,
	MockTemplate,
} from "#/testHelpers/entities";
import {
	foundationJobTags,
	getFoundationProvisionerWarnings,
	hasFoundationCapableWorkspaceDaemon,
} from "./provisionerWarnings";

const mockSharedDaemon: ProvisionerDaemon = {
	...MockFoundationProvisioner,
	id: "shared",
	job_types: [],
};

const mockImportDaemon: ProvisionerDaemon = {
	...MockFoundationProvisioner,
	id: "import",
	job_types: ["foundation_build", "template_version_import"],
};

const mockOutdatedDaemon: ProvisionerDaemon = {
	...MockFoundationProvisioner,
	id: "outdated",
	api_version: "1.20",
};

describe("foundationJobTags", () => {
	it("adds the organization scope and drops empty values", () => {
		expect(foundationJobTags({ cluster: "primary", region: "" })).toEqual({
			cluster: "primary",
			scope: "organization",
			owner: "",
		});
	});

	it("keeps the tags the server already scoped", () => {
		expect(
			foundationJobTags({ scope: "organization", owner: "", cluster: "a" }),
		).toEqual({ scope: "organization", owner: "", cluster: "a" });
	});
});

describe("getFoundationProvisionerWarnings", () => {
	it("returns no warnings for a dedicated, compatible pool", () => {
		expect(
			getFoundationProvisionerWarnings(MockFoundation, [
				MockFoundationProvisioner,
			]),
		).toEqual({ sharedDaemons: [], noCompatibleDaemon: false });
	});

	it("flags daemons that also accept template or workspace jobs", () => {
		const warnings = getFoundationProvisionerWarnings(MockFoundation, [
			MockFoundationProvisioner,
			mockSharedDaemon,
			mockImportDaemon,
		]);
		expect(warnings.sharedDaemons).toEqual([
			mockSharedDaemon,
			mockImportDaemon,
		]);
	});

	it("ignores daemons that do not run foundation builds", () => {
		const mockWorkspaceOnlyDaemon: ProvisionerDaemon = {
			...MockFoundationProvisioner,
			job_types: ["workspace_build"],
		};
		const mockEchoDaemon: ProvisionerDaemon = {
			...mockSharedDaemon,
			provisioners: ["echo"],
		};
		expect(
			getFoundationProvisionerWarnings(MockFoundation, [
				mockWorkspaceOnlyDaemon,
				mockEchoDaemon,
			]),
		).toEqual({ sharedDaemons: [], noCompatibleDaemon: true });
	});

	it("warns when no daemon reports the required API version", () => {
		const mockUnparsableDaemon: ProvisionerDaemon = {
			...MockFoundationProvisioner,
			api_version: "v1.22",
		};
		expect(
			getFoundationProvisionerWarnings(MockFoundation, [
				mockOutdatedDaemon,
				mockUnparsableDaemon,
			]).noCompatibleDaemon,
		).toBe(true);
		expect(
			getFoundationProvisionerWarnings(MockFoundation, [
				mockOutdatedDaemon,
				{ ...MockFoundationProvisioner, api_version: "1.30" },
			]).noCompatibleDaemon,
		).toBe(false);
	});

	it("warns when no daemon matches the tags", () => {
		expect(
			getFoundationProvisionerWarnings(MockFoundation, []).noCompatibleDaemon,
		).toBe(true);
	});
});

describe("hasFoundationCapableWorkspaceDaemon", () => {
	const mockWorkspaceDaemon: ProvisionerDaemon = {
		...MockProvisioner,
		provisioners: [MockTemplate.provisioner],
		job_types: ["workspace_build"],
		api_version: "1.21",
	};

	it("accepts a daemon that runs the template's workspace builds", () => {
		expect(
			hasFoundationCapableWorkspaceDaemon(MockTemplate, [mockWorkspaceDaemon]),
		).toBe(true);
	});

	it("treats a daemon without job types as accepting workspace builds", () => {
		expect(
			hasFoundationCapableWorkspaceDaemon(MockTemplate, [
				{ ...mockWorkspaceDaemon, job_types: [] },
			]),
		).toBe(true);
	});

	it("ignores daemons that cannot run the template's workspace builds", () => {
		expect(
			hasFoundationCapableWorkspaceDaemon(MockTemplate, [
				{ ...mockWorkspaceDaemon, provisioners: ["terraform"] },
				{
					...mockWorkspaceDaemon,
					job_types: ["template_version_import", "foundation_build"],
				},
				{ ...mockWorkspaceDaemon, api_version: "1.20" },
				{ ...mockWorkspaceDaemon, api_version: "v1.30" },
			]),
		).toBe(false);
	});

	it("returns false when no daemon matches the tags", () => {
		expect(hasFoundationCapableWorkspaceDaemon(MockTemplate, [])).toBe(false);
	});
});
