import { getAuthorizationKey } from "#/api/queries/authCheck";
import type * as TypesGen from "#/api/typesGenerated";
import {
	type FoundationPermissions,
	foundationPermissionChecks,
} from "#/modules/permissions/foundations";
import type { TemplateVersionFiles } from "#/utils/templateVersion";
import {
	MockOrganization,
	MockProvisionerJob,
	MockTemplate,
	MockUserOwner,
} from "./entities";

const foundationId = "test-foundation";

/** The API route of one foundation, as an MSW path. */
export const foundationRoutePath =
	"/api/experimental/organizations/:organization/foundations/:foundation";

const mockFoundationJob: TypesGen.ProvisionerJob = {
	...MockProvisionerJob,
	type: "foundation_build",
	worker_id: "test-provisioner",
	worker_name: "test-provisioner",
	tags: { pool: "infra" },
	metadata: {
		template_version_name: "",
		template_id: "",
		template_name: "",
		template_display_name: "",
		template_icon: "",
		foundation_id: foundationId,
		foundation_name: "shared-services",
	},
};

/** Version 1 of `MockFoundation`, the version of Apply #12. */
export const MockFoundationFirstVersion: TypesGen.FoundationVersion = {
	id: "test-foundation-version-1",
	foundation_id: foundationId,
	version_number: 1,
	name: "brave-turing",
	message: "Add the workspace namespace",
	file_id: "test-foundation-file-1",
	created_by_id: MockUserOwner.id,
	created_at: "2026-12-12T12:00:00Z",
};

/** Version 2 of `MockFoundation`, its latest version. */
export const MockFoundationVersion: TypesGen.FoundationVersion = {
	id: "test-foundation-version-2",
	foundation_id: foundationId,
	version_number: 2,
	name: "quiet-lovelace",
	message: "Allow egress to the package mirror",
	file_id: "test-foundation-file-2",
	created_by_id: MockUserOwner.id,
	created_at: "2026-12-16T11:54:00Z",
};

const mockFoundationTemplates: TypesGen.FoundationTemplate[] = [
	{
		id: "test-template-kubernetes-dev",
		name: "kubernetes-dev",
		attached: true,
		dependent_workspaces: 53,
		running_workspaces: 41,
		stopped_workspaces: 12,
		active_builds: 0,
	},
	{
		id: "test-template-python-agents",
		name: "python-agents",
		attached: true,
		dependent_workspaces: 21,
		running_workspaces: 18,
		stopped_workspaces: 3,
		active_builds: 0,
	},
];

/** Apply #12 of version 1, the applied build of `MockFoundation`. */
export const MockFoundationApplyBuild: TypesGen.FoundationBuild = {
	id: "test-foundation-build-12",
	foundation_id: foundationId,
	foundation_version_id: MockFoundationFirstVersion.id,
	foundation_version_name: MockFoundationFirstVersion.name,
	build_number: 12,
	action: "apply",
	initiator_id: MockUserOwner.id,
	initiator_name: MockUserOwner.username,
	job: {
		...mockFoundationJob,
		id: "test-foundation-job-12",
		input: { foundation_build_id: "test-foundation-build-12" },
		status: "succeeded",
		created_at: "2026-12-13T12:00:00Z",
		started_at: "2026-12-13T12:00:02Z",
		completed_at: "2026-12-13T12:00:21Z",
	},
	plan_build_id: "test-foundation-build-11",
	input_state_build_id: "test-foundation-build-10",
	has_state: true,
	created_at: "2026-12-13T12:00:00Z",
	updated_at: "2026-12-13T12:00:21Z",
	last_heartbeat_at: "2026-12-13T12:00:21Z",
};

/** Plan #14 of the latest version, which can be applied. */
export const MockFoundationPlanBuild: TypesGen.FoundationBuild = {
	id: "test-foundation-build-14",
	foundation_id: foundationId,
	foundation_version_id: MockFoundationVersion.id,
	foundation_version_name: MockFoundationVersion.name,
	build_number: 14,
	action: "plan",
	plan_mode: "normal",
	initiator_id: MockUserOwner.id,
	initiator_name: MockUserOwner.username,
	job: {
		...mockFoundationJob,
		id: "test-foundation-job-14",
		input: { foundation_build_id: "test-foundation-build-14" },
		status: "succeeded",
		created_at: "2026-12-16T11:58:00Z",
		started_at: "2026-12-16T11:58:00Z",
		completed_at: "2026-12-16T11:58:09Z",
	},
	input_state_build_id: MockFoundationApplyBuild.id,
	has_state: false,
	created_at: "2026-12-16T11:58:00Z",
	updated_at: "2026-12-16T11:58:09Z",
	last_heartbeat_at: "2026-12-16T11:58:09Z",
	plan_summary: {
		resource_changes: [
			{
				address: "kubernetes_network_policy.egress",
				actions: ["update"],
			},
		],
		output_changes: [],
	},
	plan_diff: [
		"  # kubernetes_network_policy.egress will be updated in-place",
		'  ~ resource "kubernetes_network_policy" "egress" {',
		'        id = "coder-workspaces/workspace-egress"',
		"      ~ spec {",
		"            # (1 unchanged attribute hidden)",
		"          ~ egress {",
		"              ~ to {",
		"                  ~ ip_block {",
		'                      ~ cidr = "10.0.0.0/8" -> "10.20.0.0/16"',
		"                    }",
		"                }",
		"              + to {",
		"                  + ip_block {",
		'                      + cidr = "140.82.112.0/20"',
		"                    }",
		"                }",
		"            }",
		"            # (1 unchanged block hidden)",
		"        }",
		"        # (1 unchanged block hidden)",
		"    }",
		"",
		"Plan: 0 to add, 1 to change, 0 to destroy.",
	].join("\n"),
	plan_review: {
		can_apply: true,
		templates: mockFoundationTemplates,
	},
};

/** An applied foundation whose latest version is not the applied one. */
export const MockFoundation: TypesGen.Foundation = {
	id: foundationId,
	organization_id: MockOrganization.id,
	name: "shared-services",
	display_name: "Shared Services",
	description: "Namespace and egress policy for Kubernetes workspaces",
	icon: "",
	provisioner: "terraform",
	provisioner_tags: { pool: "infra" },
	prevent_destroy_with_workspaces: true,
	created_by_id: MockUserOwner.id,
	created_at: "2026-12-01T12:00:00Z",
	updated_at: "2026-12-13T12:00:21Z",
	status: "applied",
	state_may_be_incomplete: false,
	latest_version_id: MockFoundationVersion.id,
	applied_build_id: MockFoundationApplyBuild.id,
	state_build_id: MockFoundationApplyBuild.id,
	outputs: [
		{
			name: "namespace",
			type: "string",
			sensitive: false,
			value: "coder-workspaces",
		},
		{
			name: "cluster_endpoint",
			type: "string",
			sensitive: false,
			value: "https://cluster.example.com:6443",
		},
		{ name: "registry_token", type: "string", sensitive: true },
	],
	templates: mockFoundationTemplates,
};

/** Apply #12 when it applied the latest version. */
export const MockFoundationApplyBuildOfLatestVersion: TypesGen.FoundationBuild =
	{
		...MockFoundationApplyBuild,
		foundation_version_id: MockFoundationVersion.id,
		foundation_version_name: MockFoundationVersion.name,
	};

/** Apply #15 of Plan #14, running on a provisioner. */
export const MockFoundationRunningApplyBuild: TypesGen.FoundationBuild = {
	...MockFoundationApplyBuild,
	id: "test-foundation-build-15",
	build_number: 15,
	foundation_version_id: MockFoundationVersion.id,
	foundation_version_name: MockFoundationVersion.name,
	plan_build_id: MockFoundationPlanBuild.id,
	input_state_build_id: MockFoundationApplyBuild.id,
	has_state: false,
	created_at: "2026-12-16T11:59:00Z",
	updated_at: "2026-12-16T11:59:55Z",
	last_heartbeat_at: "2026-12-16T11:59:55Z",
	job: {
		...mockFoundationJob,
		id: "test-foundation-job-15",
		input: { foundation_build_id: "test-foundation-build-15" },
		status: "running",
		created_at: "2026-12-16T11:59:00Z",
		started_at: "2026-12-16T11:59:02Z",
		completed_at: undefined,
	},
};

/** A foundation with a version and no apply. */
export const MockNeverAppliedFoundation: TypesGen.Foundation = {
	...MockFoundation,
	status: "never_applied",
	applied_build_id: undefined,
	state_build_id: undefined,
	outputs: undefined,
};

/** MockTemplate, attached to MockFoundation. */
export const MockAttachedTemplate: TypesGen.Template = {
	...MockTemplate,
	foundation_id: MockFoundation.id,
};

/** A second foundation of the organization, as the list route returns it. */
export const MockNetworkFoundation: TypesGen.Foundation = {
	...MockFoundation,
	id: "test-foundation-network",
	name: "network",
	display_name: "",
	description: "",
	status: "failed",
	updated_at: "2026-12-16T09:00:00Z",
	outputs: undefined,
	templates: undefined,
};

/** Every check on the foundations of the organization allowed. */
export const MockFoundationPermissions: FoundationPermissions = {
	canUpdateFoundation: true,
	canApplyFoundation: true,
	canDeleteFoundation: true,
	canAttachFoundation: true,
};

/** The query key of the checks on the foundations of `MockOrganization`. */
export const foundationPermissionsKey = getAuthorizationKey({
	checks: foundationPermissionChecks(MockOrganization.id),
});

/** A foundation with destroy protection off. */
export const MockUnprotectedFoundation: TypesGen.Foundation = {
	...MockFoundation,
	prevent_destroy_with_workspaces: false,
};

/** A foundation that has no version yet. */
export const MockFoundationWithoutVersion: TypesGen.Foundation = {
	...MockNeverAppliedFoundation,
	latest_version_id: undefined,
};

/** Versions 26 to 2, a full first page of versions, newest first. */
export const MockFoundationVersionsFirstPage: TypesGen.FoundationVersion[] =
	Array.from({ length: 25 }, (_, index) => ({
		...MockFoundationVersion,
		id: `test-foundation-version-${26 - index}`,
		version_number: 26 - index,
		name: `version-${26 - index}`,
	}));

/** The text files of `MockFoundationVersion`. */
export const MockFoundationFiles: TemplateVersionFiles = {
	"main.tf": `locals {
  cluster_endpoint = "https://cluster.example.com:6443"
}

resource "kubernetes_namespace" "workspaces" {
  metadata {
    name = "coder-workspaces"
  }
}

resource "kubernetes_network_policy" "egress" {
  metadata {
    name      = "egress"
    namespace = kubernetes_namespace.workspaces.metadata[0].name
  }

  spec {
    pod_selector {}
    policy_types = ["Egress"]
  }
}

resource "kubernetes_secret" "registry" {
  metadata {
    name      = "registry"
    namespace = kubernetes_namespace.workspaces.metadata[0].name
  }
}
`,
	"outputs.tf": `output "namespace" {
  value = kubernetes_namespace.workspaces.metadata[0].name
}

output "cluster_endpoint" {
  value = local.cluster_endpoint
}

output "registry_token" {
  value     = kubernetes_secret.registry.data["token"]
  sensitive = true
}
`,
};

export const MockFoundationPlanLogs: TypesGen.ProvisionerJobLog[] = [
	{
		id: 1,
		created_at: "2026-12-16T11:58:00Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Setting up",
		output: "",
	},
	{
		id: 2,
		created_at: "2026-12-16T11:58:01Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Planning foundation",
		output: "Terraform 1.17.1",
	},
	{
		id: 3,
		created_at: "2026-12-16T11:58:03Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Planning foundation",
		output:
			"kubernetes_namespace.workspaces: Refreshing state... [id=coder-workspaces]",
	},
	{
		id: 4,
		created_at: "2026-12-16T11:58:05Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Planning foundation",
		output:
			"kubernetes_network_policy.egress: Refreshing state... [id=coder-workspaces/workspace-egress]",
	},
	{
		id: 5,
		created_at: "2026-12-16T11:58:09Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Planning foundation",
		output: "Plan: 0 to add, 1 to change, 0 to destroy.",
	},
];

export const MockFoundationApplyLogs: TypesGen.ProvisionerJobLog[] = [
	{
		id: 1,
		created_at: "2026-12-16T11:59:40Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Setting up",
		output: "",
	},
	{
		id: 2,
		created_at: "2026-12-16T11:59:42Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Applying foundation",
		output:
			"kubernetes_network_policy.egress: Modifying... [id=coder-workspaces/workspace-egress]",
	},
	{
		id: 3,
		created_at: "2026-12-16T11:59:43Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Applying foundation",
		output:
			"kubernetes_network_policy.egress: Modifications complete after 1s [id=coder-workspaces/workspace-egress]",
	},
	{
		id: 4,
		created_at: "2026-12-16T11:59:44Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Applying foundation",
		output: "Apply complete! Resources: 0 added, 1 changed, 0 destroyed.",
	},
];

/** The notification templates of the Foundation Events group. */
export const MockFoundationNotificationTemplates: TypesGen.NotificationTemplate[] =
	[
		{
			id: "test-foundation-build-failed",
			name: "Foundation Build Failed",
			title_template:
				'Foundation "{{.Labels.foundation}}" {{.Labels.action}} failed',
			body_template:
				"Hi {{.UserName}},\n\nThe {{.Labels.action}} of foundation **{{.Labels.foundation}}** failed.",
			actions: "[]",
			group: "Foundation Events",
			method: "",
			kind: "system",
			enabled_by_default: true,
		},
		{
			id: "test-foundation-build-lost-provisioner",
			name: "Foundation Build Lost Provisioner",
			title_template:
				'Foundation "{{.Labels.foundation}}" {{.Labels.action}} lost its provisioner',
			body_template:
				"Hi {{.UserName}},\n\nThe {{.Labels.action}} of foundation **{{.Labels.foundation}}** lost its provisioner.",
			actions: "[]",
			group: "Foundation Events",
			method: "",
			kind: "system",
			enabled_by_default: true,
		},
	];

/** Plan #22 of the latest version, running on a provisioner. */
export const MockFoundationRunningPlanBuild: TypesGen.FoundationBuild = {
	...MockFoundationPlanBuild,
	id: "test-foundation-build-22",
	build_number: 22,
	created_at: "2026-12-16T11:59:30Z",
	updated_at: "2026-12-16T11:59:50Z",
	last_heartbeat_at: "2026-12-16T11:59:50Z",
	plan_summary: undefined,
	plan_diff: undefined,
	plan_review: undefined,
	job: {
		...MockFoundationPlanBuild.job,
		id: "test-foundation-job-22",
		input: { foundation_build_id: "test-foundation-build-22" },
		status: "running",
		created_at: "2026-12-16T11:59:30Z",
		started_at: "2026-12-16T11:59:31Z",
		completed_at: undefined,
	},
};

/** Plans #40 to #16, a full first page of builds, newest first. */
export const MockFoundationBuildsFirstPage: TypesGen.FoundationBuild[] =
	Array.from({ length: 25 }, (_, index) => ({
		...MockFoundationPlanBuild,
		id: `test-foundation-build-${40 - index}`,
		build_number: 40 - index,
	}));

/** Destroy plan #17, which can be applied. */
export const MockFoundationDestroyPlanBuild: TypesGen.FoundationBuild = {
	...MockFoundationPlanBuild,
	id: "test-foundation-build-17",
	build_number: 17,
	plan_mode: "destroy",
	foundation_version_id: MockFoundationFirstVersion.id,
	foundation_version_name: MockFoundationFirstVersion.name,
	job: {
		...MockFoundationPlanBuild.job,
		id: "test-foundation-job-17",
		input: { foundation_build_id: "test-foundation-build-17" },
	},
	plan_summary: {
		resource_changes: [
			{ address: "kubernetes_namespace.workspaces", actions: ["delete"] },
			{ address: "kubernetes_network_policy.egress", actions: ["delete"] },
		],
		output_changes: [
			{
				name: "namespace",
				actions: ["delete"],
				after_unknown: false,
				sensitive: false,
			},
		],
	},
	plan_diff: [
		"Terraform used the selected providers to generate the following execution",
		"plan. Resource actions are indicated with the following symbols:",
		"  - destroy",
		"",
		"Terraform will perform the following actions:",
		"",
		"  # kubernetes_namespace.workspaces will be destroyed",
		'  - resource "kubernetes_namespace" "workspaces" {',
		'      - id = "coder-workspaces" -> null',
		"    }",
		"",
		"  # kubernetes_network_policy.egress will be destroyed",
		'  - resource "kubernetes_network_policy" "egress" {',
		'      - id = "coder-workspaces/workspace-egress" -> null',
		"    }",
		"",
		"Plan: 0 to add, 0 to change, 2 to destroy.",
	].join("\n"),
};

export const MockFoundationDestroyLogs: TypesGen.ProvisionerJobLog[] = [
	{
		id: 1,
		created_at: "2026-12-16T11:59:40Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Setting up",
		output: "",
	},
	{
		id: 2,
		created_at: "2026-12-16T11:59:42Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Destroying foundation",
		output:
			"kubernetes_network_policy.egress: Destroying... [id=coder-workspaces/workspace-egress]",
	},
	{
		id: 3,
		created_at: "2026-12-16T11:59:43Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Destroying foundation",
		output:
			"kubernetes_namespace.workspaces: Destroying... [id=coder-workspaces]",
	},
	{
		id: 4,
		created_at: "2026-12-16T11:59:44Z",
		log_source: "provisioner",
		log_level: "info",
		stage: "Destroying foundation",
		output: "Destroy complete! Resources: 2 destroyed.",
	},
];
