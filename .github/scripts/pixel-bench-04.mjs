// Temporary benchmark for the pixel-storybook 0.4 canary capture path. Run
// from site/ after installing the canary. Builds Storybook like the report
// command does, then captures every story without talking to the Pixel
// platform (PIXEL_CACHE_MODE is unset, so nothing is reused).
//
// BENCH_BROWSERS=1 runs the real `pixel-storybook capture --concurrency N`.
// BENCH_BROWSERS>1 drives the same internal capture function across several
// Chromium instances, to test whether one browser is the bottleneck.
import { spawn } from "node:child_process";
import { readFileSync, realpathSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { availableParallelism, totalmem } from "node:os";
import { dirname, resolve } from "node:path";
import { monitorEventLoopDelay } from "node:perf_hooks";
import { pathToFileURL } from "node:url";
import { cpuModel, startProcSampler } from "./pixel-bench-procs.mjs";

const readCpu = () => {
	const [, ...fields] = readFileSync("/proc/stat", "utf8").split("\n")[0].trim().split(/\s+/);
	const n = fields.map(Number);
	return { idle: n[3] + n[4], total: n.slice(0, 8).reduce((a, b) => a + b, 0), steal: n[7] };
};

const run = (cmd, args, onStderr) =>
	new Promise((resolveRun, reject) => {
		const child = spawn(cmd, args, { stdio: ["ignore", "pipe", "pipe"] });
		child.stdout.on("data", (d) => process.stdout.write(d));
		child.stderr.on("data", (d) => {
			process.stderr.write(d);
			onStderr?.(d.toString());
		});
		child.on("error", reject);
		child.on("close", (code) => (code === 0 ? resolveRun() : reject(new Error(`${cmd} exited ${code}`))));
	});

const base = realpathSync("node_modules/@coder/pixel-storybook/build");
const internal = (path) => import(pathToFileURL(`${base}/${path}`).href);
const { loadConfig } = await internal("config.js");
const { path: configPath, config } = await loadConfig(process.cwd());

const halfCpus = Math.max(1, Math.floor(availableParallelism() / 2));
const requested = Number(process.env.BENCH_CONCURRENCY ?? "0");
const concurrency = requested === 0 ? halfCpus : requested;
const browsers = Math.max(1, Number(process.env.BENCH_BROWSERS ?? "1"));
const result = {
	engine: "0.4-canary",
	runner: process.env.BENCH_RUNNER ?? "local",
	rep: process.env.BENCH_REP ?? "",
	cpus: availableParallelism(),
	cpuModel: cpuModel(),
	memGiB: Math.round(totalmem() / 2 ** 30),
	concurrency,
	browsers,
	chromeArgs: "",
	harness: browsers > 1 ? "internal" : "cli",
};

let t = performance.now();
if (process.env.BENCH_SKIP_BUILD !== "true") {
	await run("sh", ["-c", config.storybook.buildCommand]);
}
result.buildSec = (performance.now() - t) / 1000;

let snapshots;
const cpuStart = readCpu();
let stopProcs;
if (browsers === 1) {
	const args = ["exec", "pixel-storybook", "capture", "--json-summary", "/tmp/pixel-summary.json", "--concurrency", String(concurrency)];
	if (process.env.BENCH_FILTER) args.push(process.env.BENCH_FILTER);
	let totals = "";
	stopProcs = startProcSampler();
	t = performance.now();
	await run("pnpm", args, (s) => {
		const m = s.match(/Captured \d+ snapshots in [\d.]+s[^\n]*/);
		if (m) totals = m[0];
	});
	result.wallSec = (performance.now() - t) / 1000;
	// Capture time as the CLI measures it, excluding browser launch and discovery.
	result.shotsSec = Number(totals.match(/in ([\d.]+)s/)?.[1] ?? result.wallSec);
	result.collectSec = result.wallSec - result.shotsSec;
	result.totals = totals;
	({ snapshots } = JSON.parse(readFileSync("/tmp/pixel-summary.json", "utf8")));
} else {
	const { serveDirectory } = await internal("storybook/server.js");
	const { discoverStories, expandViewports, selectStories } = await internal("storybook/stories.js");
	const { captureStory } = await internal("capture/capture.js");
	const { forEachConcurrently } = await internal("pool.js");
	const { chromium } = createRequire(`${base}/cli.js`)("playwright-core");
	const server = await serveDirectory(resolve(dirname(configPath), config.storybook.outputDirectory));
	t = performance.now();
	const instances = await Promise.all(Array.from({ length: browsers }, () => chromium.launch()));
	let stories = await discoverStories(instances[0], server.url, 120_000, config.matrix);
	if (process.env.BENCH_FILTER) stories = selectStories(stories, [process.env.BENCH_FILTER]);
	const variants = expandViewports(stories);
	result.collectSec = (performance.now() - t) / 1000;
	const groups = instances.map(() => []);
	variants.forEach((v, i) => groups[i % browsers].push(v));
	snapshots = [];
	const lag = monitorEventLoopDelay({ resolution: 20 });
	lag.enable();
	const nodeCpuStart = process.cpuUsage();
	stopProcs = startProcSampler();
	t = performance.now();
	const per = Math.max(1, Math.round(concurrency / browsers));
	await Promise.all(
		groups.map((g, k) =>
			forEachConcurrently(g, per, async (story) => {
				snapshots.push(await captureStory(instances[k], server.url, story, config.storybook));
			}),
		),
	);
	result.shotsSec = (performance.now() - t) / 1000;
	const nodeCpu = process.cpuUsage(nodeCpuStart);
	result.nodeCores = (nodeCpu.user + nodeCpu.system) / 1e6 / result.shotsSec;
	lag.disable();
	result.eventLoopLagP99Ms = lag.percentile(99) / 1e6;
	await Promise.all([...instances.map((b) => b.close()), server.close()]);
	snapshots = snapshots.map(({ image: _image, digest, ...rest }) => ({ ...rest, ...digest }));
}
result.procs = stopProcs();
const cpuEnd = readCpu();

result.shots = snapshots.length;
result.shotsPerSec = snapshots.length / result.shotsSec;
result.failed = snapshots.filter((s) => s.outcome === "fail").length;
result.unstable = snapshots.filter((s) => s.outcome === "pass" && !s.stable).length;
result.timeout = snapshots.filter((s) => s.warnings?.some((w) => w.includes("didn't finish rendering"))).length;
result.noImage = snapshots.filter((s) => !s.pixelsSha256).length;
result.cpuBusyAvg = 1 - (cpuEnd.idle - cpuStart.idle) / (cpuEnd.total - cpuStart.total);
result.stealFrac = (cpuEnd.steal - cpuStart.steal) / (cpuEnd.total - cpuStart.total);
result.failedIds = snapshots.filter((s) => s.outcome === "fail").map((s) => s.storyId).slice(0, 50);
result.unstableIds = snapshots.filter((s) => s.outcome === "pass" && !s.stable).map((s) => s.storyId).slice(0, 50);

writeFileSync(process.env.BENCH_OUT ?? "bench-result.json", `${JSON.stringify(result, null, 2)}\n`);
console.log(`PIXEL_BENCH ${JSON.stringify(result)}`);
