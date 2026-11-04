import type { ProvisionerDaemon } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationProvisioner,
} from "#/testHelpers/entities";
import {
	foundationJobTags,
	getFoundationProvisionerWarnings,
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
