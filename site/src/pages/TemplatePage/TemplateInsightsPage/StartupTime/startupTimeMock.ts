import type {
	PrebuildOutcome,
	StageId,
	StageTiming,
	StartInitiator,
	StartType,
	WorkspaceStartTiming,
} from "./startupTimeModel";

/**
 * PoC only: generates a deterministic history of workspace starts for one
 * template, shaped like the coder-kata dogfood template. The data tells a few
 * stories on purpose: a template version that slowed startup, a Monday morning
 * provisioner queue, a burst of creations that emptied the prebuild pool, slow
 * image pulls in a far region, and a handful of failures.
 */

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

const HISTORY_DAYS = 60;

export type MockTemplateVersion = {
	name: string;
	pushedAt: number;
	change: string;
};

type MockPreset = {
	name: string;
	prebuildInstances: number;
	farFromCoder: boolean;
};

export type MockStartupDataset = {
	/** Data ends here. Time ranges in the panel are relative to this. */
	generatedAt: number;
	starts: readonly WorkspaceStartTiming[];
	versions: readonly MockTemplateVersion[];
	presets: readonly MockPreset[];
	provisionerDaemons: number;
	image: string;
};

const MOCK_PRESETS: readonly MockPreset[] = [
	{ name: "Pittsburgh", prebuildInstances: 3, farFromCoder: false },
	{ name: "Helsinki", prebuildInstances: 0, farFromCoder: false },
	{ name: "Sydney", prebuildInstances: 0, farFromCoder: true },
];

const VERSION_HISTORY = [
	{ name: "v40", daysAgo: 75, change: "Baseline" },
	{ name: "v41", daysAgo: 41, change: "Updated code-server" },
	{ name: "v42", daysAgo: 22, change: "Shallow clone of coder/coder" },
	{
		name: "v43",
		daysAgo: 6,
		// sentence-case-expect: names a template's startup script.
		change: "Added a blocking Warm Go build cache script",
	},
] as const;

const FIRST_NAMES = [
	"Ava",
	"Ben",
	"Chloe",
	"Dev",
	"Elena",
	"Felix",
	"Grace",
	"Hiro",
	"Isla",
	"Jonah",
	"Kira",
	"Liam",
	"Maya",
	"Noah",
	"Olivia",
	"Priya",
	"Quinn",
	"Rosa",
	"Sam",
	"Tara",
	"Umar",
	"Vera",
	"Wes",
	"Xin",
	"Yara",
	"Zane",
	"Amir",
	"Bea",
	"Cole",
	"Dana",
	"Eli",
	"Fatima",
	"Gabe",
	"Hana",
	"Ivan",
	"Jade",
	"Kofi",
	"Lena",
	"Milo",
	"Nina",
	"Omar",
	"Paula",
];

const LAST_NAMES = [
	"Nguyen",
	"Patel",
	"Garcia",
	"Kim",
	"Okafor",
	"Schmidt",
	"Rossi",
	"Tanaka",
	"Silva",
	"Cohen",
	"Murphy",
	"Novak",
	"Haddad",
	"Larsen",
	"Mendez",
	"Wright",
	"Ito",
	"Dubois",
	"Khan",
	"Moreau",
];

const SECOND_WORKSPACES = ["kata", "review", "scratch", "main", "docs"];
const TASK_WORDS = [
	"flaky-test",
	"oauth-fix",
	"perf-spike",
	"ui-polish",
	"db-migration",
	"agent-logs",
	"prebuild-bug",
	"ssh-keys",
];

type Rng = () => number;

const hashSeed = (value: string): number => {
	let hash = 2166136261;
	for (let i = 0; i < value.length; i++) {
		hash ^= value.charCodeAt(i);
		hash = Math.imul(hash, 16777619);
	}
	return hash >>> 0;
};

const createRng = (seed: number): Rng => {
	let state = seed;
	return () => {
		state = (state + 0x6d2b79f5) | 0;
		let t = Math.imul(state ^ (state >>> 15), 1 | state);
		t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
		return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
	};
};

const gaussian = (rng: Rng) => {
	const u = 1 - rng();
	const v = rng();
	return Math.sqrt(-2 * Math.log(u)) * Math.cos(2 * Math.PI * v);
};

/** Log-normal sample around a median, in milliseconds. */
const around = (rng: Rng, medianSeconds: number, spread = 0.3) =>
	medianSeconds * SECOND * Math.exp(spread * gaussian(rng));

const between = (rng: Rng, minSeconds: number, maxSeconds: number) =>
	(minSeconds + rng() * (maxSeconds - minSeconds)) * SECOND;

const pick = <T>(rng: Rng, items: readonly T[]): T =>
	items[Math.floor(rng() * items.length)];

const fakeId = (rng: Rng) => {
	const hex = () =>
		Math.floor(rng() * 0x10000)
			.toString(16)
			.padStart(4, "0");
	return `${hex()}${hex()}-${hex()}-4${hex().slice(1)}-a${hex().slice(1)}-${hex()}${hex()}${hex()}`;
};

type MockUser = {
	id: string;
	username: string;
	name: string;
	preset: MockPreset;
	dotfiles: boolean;
	personalize: boolean;
	autostart: boolean;
	activity: number;
	workspaces: string[];
};

type StartEvent = {
	at: number;
	user: MockUser;
	kind: "create" | "restart";
	initiator: StartInitiator;
	workspaceName: string;
};

type FailureKind =
	| "apply_quota"
	| "image_pull_timeout"
	| "agent_timeout"
	| "script_failed"
	| "claim_reconnect";

type StartContext = {
	rng: Rng;
	user: MockUser;
	type: StartType;
	version: string;
	at: number;
	mondayRush: boolean;
	failure: FailureKind | null;
};

class TimelineBuilder {
	readonly stages: StageTiming[] = [];
	cursor = 0;
	failedStage: StageId | null = null;
	error: string | null = null;

	add(
		stage: StageId,
		durationMs: number,
		name: string | null = null,
		failed = false,
	) {
		const duration = Math.max(1, Math.round(durationMs));
		this.stages.push({
			stage,
			name,
			start_offset_ms: this.cursor,
			duration_ms: duration,
			blocks_ready: true,
			failed,
		});
		this.cursor += duration;
	}

	fail(stage: StageId, error: string) {
		this.failedStage = stage;
		this.error = error;
	}
}

const createUsers = (rng: Rng): MockUser[] =>
	FIRST_NAMES.map((first, index) => {
		const last = pick(rng, LAST_NAMES);
		const presetRoll = rng();
		const preset =
			presetRoll < 0.68
				? MOCK_PRESETS[0]
				: presetRoll < 0.88
					? MOCK_PRESETS[1]
					: MOCK_PRESETS[2];
		const workspaces = ["dev"];
		if (rng() < 0.6) {
			workspaces.push(pick(rng, SECOND_WORKSPACES));
		}
		return {
			id: `user-${index + 1}`,
			username: `${first}-${last}`.toLowerCase(),
			name: `${first} ${last}`,
			preset,
			dotfiles: rng() < 0.6,
			personalize: rng() < 0.3,
			autostart: rng() < 0.3,
			activity: 0.6 + rng() * 0.6,
			workspaces,
		};
	});

const newWorkspaceName = (rng: Rng) =>
	rng() < 0.5
		? `pr-${Math.floor(20000 + rng() * 14000)}`
		: `task-${pick(rng, TASK_WORDS)}`;

const atHour = (day: Date, hours: number) => {
	const date = new Date(day);
	date.setHours(0, 0, 0, 0);
	return date.getTime() + hours * HOUR;
};

const createEvents = (
	rng: Rng,
	users: readonly MockUser[],
	end: number,
): StartEvent[] => {
	const events: StartEvent[] = [];
	const firstDay = new Date(end - HISTORY_DAYS * DAY);
	firstDay.setHours(0, 0, 0, 0);

	for (let dayIndex = 0; dayIndex <= HISTORY_DAYS; dayIndex++) {
		const day = new Date(firstDay);
		day.setDate(firstDay.getDate() + dayIndex);
		const weekend = day.getDay() === 0 || day.getDay() === 6;

		for (const user of users) {
			const autostarted = user.autostart && !weekend;
			if (autostarted) {
				events.push({
					at: atHour(day, 8) + between(rng, 0, 240),
					user,
					kind: "restart",
					initiator: "autostart",
					workspaceName: user.workspaces[0],
				});
			}

			const active = rng() < (weekend ? 0.07 : 0.88 * user.activity);
			if (!active) {
				continue;
			}
			if (!autostarted) {
				const hour = Math.min(19, Math.max(6.5, 9.2 + gaussian(rng) * 1.1));
				events.push({
					at: atHour(day, hour),
					user,
					kind: "restart",
					initiator: "person",
					workspaceName: pick(rng, user.workspaces),
				});
			}

			const extraRoll = rng();
			const extra =
				extraRoll < 0.45 ? 0 : extraRoll < 0.8 ? 1 : extraRoll < 0.95 ? 2 : 3;
			for (let i = 0; i < extra; i++) {
				const create = rng() < 0.5;
				events.push({
					at: atHour(day, 10.5 + rng() * 8),
					user,
					kind: create ? "create" : "restart",
					initiator: "person",
					workspaceName: create
						? newWorkspaceName(rng)
						: pick(rng, user.workspaces),
				});
			}
		}
	}

	// An onboarding session three days ago: many people create workspaces from
	// the prebuilt preset within half an hour, which empties the prebuild pool.
	const burstDay = new Date(end - 3 * DAY);
	const burstStart = atHour(burstDay, 10) + 5 * MINUTE;
	const prebuiltUsers = users.filter((user) => user.preset.prebuildInstances);
	for (const [index, user] of prebuiltUsers.slice(0, 14).entries()) {
		events.push({
			at: burstStart + index * between(rng, 60, 130),
			user,
			kind: "create",
			initiator: "person",
			workspaceName: `onboarding-${index + 1}`,
		});
	}

	return events.filter((event) => event.at < end).sort((a, b) => a.at - b.at);
};

const versionAt = (at: number, end: number) => {
	let active: string = VERSION_HISTORY[0].name;
	for (const version of VERSION_HISTORY) {
		if (versionPushedAt(version.daysAgo, end) <= at) {
			active = version.name;
		}
	}
	return active;
};

const versionPushedAt = (daysAgo: number, end: number) => {
	const day = new Date(end - daysAgo * DAY);
	return atHour(day, 14) + 10 * MINUTE;
};

const previousVersion = (version: string) => {
	const index = VERSION_HISTORY.findIndex((v) => v.name === version);
	return index > 0 ? VERSION_HISTORY[index - 1].name : version;
};

const versionNumber = (version: string) => Number(version.slice(1));

const isMondayRush = (at: number) => {
	const date = new Date(at);
	const hour = date.getHours() + date.getMinutes() / 60;
	return date.getDay() === 1 && hour >= 8 && hour < 10.5;
};

const rollFailure = (
	rng: Rng,
	type: StartType,
	user: MockUser,
	version: string,
): FailureKind | null => {
	if (rng() < 0.003 && type !== "prebuild_claim") {
		return "apply_quota";
	}
	if (
		rng() < (user.preset.farFromCoder ? 0.025 : 0.004) &&
		type !== "prebuild_claim"
	) {
		return "image_pull_timeout";
	}
	if (rng() < 0.002) {
		return "agent_timeout";
	}
	if (rng() < 0.007 + (versionNumber(version) >= 43 ? 0.012 : 0)) {
		return "script_failed";
	}
	if (type === "prebuild_claim" && rng() < 0.006) {
		return "claim_reconnect";
	}
	return null;
};

type ScriptPlan = {
	name: string;
	blocksReady: boolean;
	durationMs: number;
};

const planScripts = (ctx: StartContext): ScriptPlan[] => {
	const { rng, user, type, version } = ctx;
	const scripts: ScriptPlan[] = [];
	const warmCache = versionNumber(version) >= 43;

	if (type === "prebuild_claim") {
		scripts.push({
			name: "Fetch latest changes",
			blocksReady: true,
			durationMs: around(rng, 3.5, 0.5),
		});
	} else {
		scripts.push({
			// sentence-case-expect: Docker is a product name.
			name: "Start Docker daemon",
			blocksReady: true,
			durationMs: around(rng, 4, 0.3),
		});
		scripts.push(
			type === "new"
				? {
						name: "Clone coder/coder",
						blocksReady: true,
						durationMs: around(
							rng,
							versionNumber(version) >= 42 ? 36 : 68,
							0.25,
						),
					}
				: {
						name: "Fetch latest changes",
						blocksReady: true,
						durationMs: around(rng, 4.5, 0.5),
					},
		);
	}
	if (user.dotfiles) {
		scripts.push({
			name: "Install dotfiles",
			blocksReady: true,
			durationMs: around(rng, 7, 0.5),
		});
	}
	if (user.personalize) {
		scripts.push({
			name: "Personalize",
			blocksReady: true,
			durationMs: around(rng, 3, 0.6),
		});
	}
	if (warmCache) {
		scripts.push({
			// sentence-case-expect: Go is a language name.
			name: "Warm Go build cache",
			blocksReady: true,
			durationMs: around(
				rng,
				type === "prebuild_claim" ? 7 : type === "new" ? 40 : 30,
				0.28,
			),
		});
	}
	scripts.push({
		name: "code-server",
		blocksReady: false,
		durationMs: around(rng, type === "prebuild_claim" ? 3 : 6, 0.3),
	});
	if (type !== "prebuild_claim") {
		scripts.push({
			// sentence-case-expect: Claude Code is a product name.
			name: "Install Claude Code",
			blocksReady: false,
			durationMs: around(rng, 14, 0.4),
		});
	}
	return scripts;
};

const addScripts = (timeline: TimelineBuilder, ctx: StartContext) => {
	const scripts = planScripts(ctx);
	const start = timeline.cursor;
	let readyAt = start;
	let failedScript: ScriptPlan | undefined;
	if (ctx.failure === "script_failed") {
		failedScript =
			scripts.find((script) => script.name === "Warm Go build cache") ??
			scripts.find((script) => script.name === "Install dotfiles") ??
			scripts[0];
	}

	for (const script of scripts) {
		const failed = script === failedScript;
		const duration = Math.max(
			1,
			Math.round(failed ? script.durationMs * 0.6 : script.durationMs),
		);
		timeline.stages.push({
			stage: "startup_script",
			name: script.name,
			start_offset_ms: start,
			duration_ms: duration,
			blocks_ready: script.blocksReady,
			failed,
		});
		if (script.blocksReady && !failedScript) {
			readyAt = Math.max(readyAt, start + duration);
		}
		if (failed) {
			readyAt = start + duration;
			timeline.fail(
				"startup_script",
				`Startup script "${script.name}" exited with code ${script.name === "Warm Go build cache" ? 2 : 1}`,
			);
		}
	}
	timeline.cursor = readyAt;
};

const buildFullStart = (timeline: TimelineBuilder, ctx: StartContext) => {
	const { rng, type, user, mondayRush, failure } = ctx;
	const isNew = type === "new";
	const far = user.preset.farFromCoder;

	timeline.add("terraform_init", around(rng, 3.4, 0.35));
	timeline.add("terraform_plan", around(rng, isNew ? 6.5 : 5.2, 0.3));
	timeline.add("terraform_apply", between(rng, 0.1, 0.3), "coder_agent.dev");
	timeline.add(
		"terraform_apply",
		isNew ? around(rng, 5, 0.4) : between(rng, 0.3, 0.8),
		"kubernetes_persistent_volume_claim.home",
	);
	if (failure === "apply_quota") {
		timeline.add(
			"terraform_apply",
			around(rng, 3, 0.3),
			"kubernetes_pod.main",
			true,
		);
		timeline.fail(
			"terraform_apply",
			'Terraform apply failed on kubernetes_pod.main: exceeded quota "compute-resources"',
		);
		return;
	}
	timeline.add("terraform_apply", around(rng, 6, 0.3), "kubernetes_pod.main");
	timeline.add("terraform_apply", between(rng, 0.2, 0.6), "coder_app (6 apps)");
	timeline.add("gap", between(rng, 0.4, 2.5));

	const coldNode = rng() < (mondayRush ? 0.25 : 0.05);
	timeline.add(
		"compute_boot",
		around(rng, 14, 0.3) + (coldNode ? between(rng, 70, 190) : 0),
	);

	const uncachedChance = far ? 0.35 : isNew ? 0.25 : 0.12;
	const uncached = coldNode || rng() < uncachedChance;
	if (failure === "image_pull_timeout") {
		timeline.add("image_pull", 5 * MINUTE, null, true);
		timeline.fail("image_pull", "Image pull timed out after 5 minutes");
		return;
	}
	timeline.add(
		"image_pull",
		uncached ? around(rng, far ? 72 : 52, 0.3) : around(rng, 1.2, 0.4),
	);
	timeline.add(
		"volume_attach",
		(isNew ? around(rng, 11, 0.3) : around(rng, 3.5, 0.4)) +
			(rng() < 0.04 ? between(rng, 25, 80) : 0),
	);
	timeline.add("agent_download", around(rng, far ? 9 : 3.2, 0.4));
	if (failure === "agent_timeout") {
		timeline.add("agent_connect", 2 * MINUTE, null, true);
		timeline.fail("agent_connect", "Agent didn't connect within 2 minutes");
		return;
	}
	timeline.add("agent_connect", around(rng, far ? 2.4 : 1.1, 0.4));
	timeline.add("gap", between(rng, 0.2, 1.2));
	addScripts(timeline, ctx);
};

const buildClaim = (timeline: TimelineBuilder, ctx: StartContext) => {
	const { rng, failure } = ctx;
	timeline.add("claim_provision", around(rng, 26, 0.25));
	if (failure === "claim_reconnect") {
		timeline.add("claim_reconnect", 2 * MINUTE, null, true);
		timeline.fail(
			"claim_reconnect",
			"Prebuilt agent didn't reconnect after the claim",
		);
		return;
	}
	if (failure === "agent_timeout") {
		timeline.add("claim_reconnect", 2 * MINUTE, null, true);
		timeline.fail("claim_reconnect", "Agent didn't reconnect within 2 minutes");
		return;
	}
	timeline.add("claim_reconnect", around(rng, 4.5, 0.35));
	timeline.add("gap", between(rng, 0.2, 1));
	addScripts(timeline, ctx);
};

const buildStart = (
	ctx: StartContext,
	event: StartEvent,
	prebuild: PrebuildOutcome | null,
): WorkspaceStartTiming => {
	const { rng } = ctx;
	const timeline = new TimelineBuilder();
	const queueMs =
		around(rng, 0.9, 0.6) +
		(ctx.mondayRush && rng() < 0.75 ? between(rng, 15, 100) : 0);
	timeline.add("queue", queueMs);

	if (ctx.type === "prebuild_claim") {
		buildClaim(timeline, ctx);
	} else {
		buildFullStart(timeline, ctx);
	}

	return {
		build_id: fakeId(rng),
		workspace_name: event.workspaceName,
		owner: {
			id: event.user.id,
			username: event.user.username,
			name: event.user.name,
		},
		template_version_name: ctx.version,
		preset_name: event.user.preset.name,
		start_type: ctx.type,
		initiator: event.initiator,
		prebuild_outcome: prebuild,
		requested_at: new Date(event.at).toISOString(),
		status: timeline.failedStage ? "failed" : "ready",
		duration_ms: timeline.cursor,
		failed_stage: timeline.failedStage,
		error: timeline.error,
		stages: timeline.stages,
	};
};

/**
 * Builds a stable dataset for a template. Data ends at the start of the
 * current hour, so numbers don't move between page loads within an hour.
 */
export const generateMockStartupDataset = (
	seed: string,
	now: Date,
): MockStartupDataset => {
	const rng = createRng(hashSeed(seed));
	const endDate = new Date(now);
	endDate.setMinutes(0, 0, 0);
	const end = endDate.getTime();

	const users = createUsers(rng);
	const events = createEvents(rng, users, end);

	let poolAvailable = MOCK_PRESETS[0].prebuildInstances;
	const poolRefills: number[] = [];
	const starts: WorkspaceStartTiming[] = [];

	for (const event of events) {
		while (poolRefills.length > 0 && poolRefills[0] <= event.at) {
			poolRefills.shift();
			poolAvailable++;
		}

		let type: StartType = event.kind === "create" ? "new" : "restart";
		let prebuild: PrebuildOutcome | null = null;
		if (event.kind === "create" && event.user.preset.prebuildInstances > 0) {
			if (poolAvailable > 0) {
				poolAvailable--;
				poolRefills.push(event.at + around(rng, 11 * 60, 0.2));
				poolRefills.sort((a, b) => a - b);
				type = "prebuild_claim";
				prebuild = "claimed";
			} else {
				prebuild = "missed";
			}
		}

		const activeVersion = versionAt(event.at, end);
		const version =
			type === "restart" && rng() < 0.15
				? previousVersion(activeVersion)
				: activeVersion;
		const ctx: StartContext = {
			rng,
			user: event.user,
			type,
			version,
			at: event.at,
			mondayRush: isMondayRush(event.at),
			failure: rollFailure(rng, type, event.user, version),
		};
		starts.push(buildStart(ctx, event, prebuild));
	}

	return {
		generatedAt: end,
		starts,
		versions: VERSION_HISTORY.map((version) => ({
			name: version.name,
			pushedAt: versionPushedAt(version.daysAgo, end),
			change: version.change,
		})),
		presets: MOCK_PRESETS,
		provisionerDaemons: 2,
		image: "codercom/oss-dogfood:26.04",
	};
};
