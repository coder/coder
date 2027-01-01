/**
 * Proof of concept for the "Workspace Startup Time Analytics" PRD.
 *
 * The UI is built on one discrete record per workspace start, with every stage
 * on a single timeline. Every aggregate in the panel is computed from these
 * records, so the same records can feed telemetry, exports, and metrics.
 */

export type StartType = "new" | "restart" | "prebuild_claim";

/** Who asked for the start. Nobody waits on scheduled starts. */
export type StartInitiator = "person" | "autostart";

/** Set for creations on a preset that keeps prebuilt workspaces. */
export type PrebuildOutcome = "claimed" | "missed";

type StartStatus = "ready" | "failed";

/** Who can make a stage faster. */
export type StageOwner = "coder" | "customer" | "unknown";

/** Whether Coder records the stage today, for the engineering notes. */
export type Instrumentation = "measured" | "inferred" | "missing";

export type StageId =
	| "queue"
	| "terraform_init"
	| "terraform_plan"
	| "terraform_apply"
	| "compute_boot"
	| "image_pull"
	| "volume_attach"
	| "agent_download"
	| "agent_connect"
	| "claim_provision"
	| "claim_reconnect"
	| "startup_script"
	| "gap";

export type StageGroupId =
	| "queue"
	| "provisioning"
	| "infrastructure"
	| "agent"
	| "claim"
	| "scripts"
	| "unmeasured";

export type StageTiming = {
	stage: StageId;
	/** Terraform resource address or startup script name, when the stage has one. */
	name: string | null;
	/** Milliseconds after the start was requested. */
	start_offset_ms: number;
	duration_ms: number;
	/** False for startup scripts that run in the background and don't block ready. */
	blocks_ready: boolean;
	failed: boolean;
};

export type WorkspaceStartTiming = {
	build_id: string;
	workspace_name: string;
	owner: { id: string; username: string; name: string };
	template_version_name: string;
	preset_name: string;
	start_type: StartType;
	initiator: StartInitiator;
	prebuild_outcome: PrebuildOutcome | null;
	requested_at: string;
	status: StartStatus;
	/** Time from the request until ready, or until the start failed. */
	duration_ms: number;
	failed_stage: StageId | null;
	error: string | null;
	stages: readonly StageTiming[];
};

export type StageGroup = {
	id: StageGroupId;
	label: string;
	runsIn: string;
	description: string;
};

type StageDefinition = {
	group: StageGroupId;
	label: string;
	owner: StageOwner;
	instrumentation: Instrumentation;
	/** Plain explanation for admins. */
	description: string;
	/** What it takes to measure the stage, for the engineering notes. */
	engineeringNote: string;
};

export const STAGE_GROUPS: readonly StageGroup[] = [
	{
		id: "queue",
		label: "Queue",
		runsIn: "Coder server",
		description: "Waiting for a free provisioner to pick up the build.",
	},
	{
		id: "provisioning",
		label: "Provisioning",
		runsIn: "Provisioner",
		description:
			"Terraform prepares the template, plans the changes, and creates your resources.",
	},
	{
		id: "infrastructure",
		label: "Infrastructure boot",
		runsIn: "Your cloud",
		description:
			"Your machine or pod boots, pulls its image, and attaches its disks.",
	},
	{
		id: "agent",
		label: "Coder agent",
		runsIn: "Workspace",
		description: "The Coder agent downloads, starts, and connects to Coder.",
	},
	{
		id: "claim",
		label: "Prebuild claim",
		runsIn: "Provisioner and workspace",
		description:
			"Handing a prebuilt workspace to its new owner. Only happens on prebuild claims.",
	},
	{
		id: "scripts",
		label: "Startup scripts",
		runsIn: "Workspace",
		description:
			"Your startup scripts. Only scripts that block login count toward ready.",
	},
	{
		id: "unmeasured",
		label: "Not measured yet",
		runsIn: "Between stages",
		description: "Gaps between stages that nothing measures today.",
	},
];

export const STAGES: Record<StageId, StageDefinition> = {
	queue: {
		group: "queue",
		label: "Waiting for a provisioner",
		owner: "coder",
		instrumentation: "inferred",
		description:
			"The build waits here when every provisioner is busy, for example when many workspaces start at once.",
		engineeringNote:
			"Inferable from the provisioner job's created_at and started_at. Not shown in build timings today.",
	},
	terraform_init: {
		group: "provisioning",
		label: "Terraform init (providers and modules)",
		owner: "coder",
		instrumentation: "measured",
		description:
			"Downloads Terraform providers and modules. Caching can make this close to zero.",
		engineeringNote: "Recorded as the init stage of provisioner timings.",
	},
	terraform_plan: {
		group: "provisioning",
		label: "Terraform plan",
		owner: "coder",
		instrumentation: "measured",
		description: "Works out what needs to change before anything is created.",
		engineeringNote: "Recorded as the plan stage of provisioner timings.",
	},
	terraform_apply: {
		group: "provisioning",
		label: "Create resources",
		owner: "customer",
		instrumentation: "measured",
		description:
			"Creates or updates the resources in your template, one row per resource.",
		engineeringNote:
			"Recorded per resource in provisioner timings. Resource names stay out of telemetry.",
	},
	compute_boot: {
		group: "infrastructure",
		label: "Machine or pod boot",
		owner: "customer",
		instrumentation: "missing",
		description:
			"Scheduling and booting your VM or pod. A new node from the autoscaler can add minutes.",
		engineeringNote:
			"Hidden inside the connect stage today (coder/coder#16535). Needs boot time reported by the agent or the platform.",
	},
	image_pull: {
		group: "infrastructure",
		label: "Image pull",
		owner: "customer",
		instrumentation: "missing",
		description:
			"Downloading the workspace image. Fast when the node has it cached, slow when it does not.",
		engineeringNote:
			// sentence-case-expect: Kubernetes is a product name.
			"Hidden inside the connect stage today. Needs container runtime or Kubernetes events.",
	},
	volume_attach: {
		group: "infrastructure",
		label: "Disk attach",
		owner: "customer",
		instrumentation: "missing",
		description: "Attaching or creating the persistent home disk.",
		engineeringNote: "Hidden inside the connect stage today.",
	},
	agent_download: {
		group: "agent",
		label: "Agent download",
		owner: "coder",
		instrumentation: "missing",
		description:
			"Downloading the Coder agent into the workspace. Slower in regions far from the Coder server.",
		engineeringNote:
			"Hidden inside the connect stage today. The agent can report its own process start time.",
	},
	agent_connect: {
		group: "agent",
		label: "Agent connect",
		owner: "coder",
		instrumentation: "measured",
		description: "The agent authenticates and connects to Coder.",
		engineeringNote:
			"Recorded as agent connection timings, but they start at agent creation, so they include boot and download.",
	},
	claim_provision: {
		group: "claim",
		label: "Claim provisioning (Terraform re-run)",
		owner: "coder",
		instrumentation: "measured",
		description:
			"Terraform runs again to give the prebuilt workspace to its new owner. Usually nothing changes.",
		engineeringNote:
			"Recorded as a normal build today, so claims and full builds are mixed together.",
	},
	claim_reconnect: {
		group: "claim",
		label: "Agent restart and reconnect",
		owner: "coder",
		instrumentation: "missing",
		description:
			"The prebuilt agent restarts with its new owner's credentials and reconnects.",
		engineeringNote: "Not recorded. Needs agent reinitialization timings.",
	},
	startup_script: {
		group: "scripts",
		label: "Startup script",
		owner: "customer",
		instrumentation: "measured",
		description:
			"Scripts from your template. Scripts that block login count toward ready; background scripts do not.",
		engineeringNote:
			"Recorded per script in agent script timings, with start_blocks_login on the script.",
	},
	gap: {
		group: "unmeasured",
		label: "Time between stages",
		owner: "unknown",
		instrumentation: "missing",
		description:
			"Time that falls between measured stages. Shrinks as more stages are measured.",
		engineeringNote:
			"Whatever is left over once every stage above shares a single timeline.",
	},
};

type OwnerDefinition = {
	label: string;
	shortLabel: string;
	description: string;
	/** Tailwind background class for bars and legend dots. */
	barClassName: string;
	/** CSS color for charts. */
	color: string;
};

export const OWNERS: Record<StageOwner, OwnerDefinition> = {
	coder: {
		label: "Coder",
		shortLabel: "Coder",
		description:
			"Time Coder can make faster: the queue, Terraform setup and planning, the agent, and prebuild claims.",
		barClassName: "bg-highlight-sky",
		color: "hsl(var(--highlight-sky))",
	},
	customer: {
		label: "Your template and infrastructure",
		shortLabel: "Template and infra",
		description:
			"Time you can make faster: creating your resources, booting machines, pulling images, and your startup scripts.",
		// Purple is reserved for brand and AI cues in the 2027 visual direction.
		barClassName: "bg-highlight-orange",
		color: "hsl(var(--highlight-orange))",
	},
	unknown: {
		label: "Not measured yet",
		shortLabel: "Not measured",
		description: "Gaps between stages that nothing measures today.",
		barClassName: "bg-content-disabled",
		color: "hsl(var(--content-disabled))",
	},
};

export const OWNER_ORDER: readonly StageOwner[] = [
	"coder",
	"customer",
	"unknown",
];

export const START_TYPE_LABELS: Record<StartType, string> = {
	new: "New workspace",
	restart: "Restart",
	prebuild_claim: "Prebuild claim",
};

export const INSTRUMENTATION_LABELS: Record<Instrumentation, string> = {
	measured: "Measured today",
	inferred: "Can be inferred today",
	missing: "Needs new measurement",
};
