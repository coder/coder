// Temporary benchmark for the Storybook snapshot job. It runs the same build,
// story discovery, and capture loop as pixel-storybook 0.3.0's runner, but
// never talks to the Pixel platform: every network call through fetch throws,
// and shots are counted locally instead of reported. 0.3.0 has no reuse or
// skip logic, so every run captures every story.
//
// Environment:
//   BENCH_CONCURRENCY  total in-flight shots (0 = pixel-storybook's auto default)
//   BENCH_BROWSERS     number of Chromium instances to split shots across (default 1)
//   BENCH_CHROME_ARGS  extra Chromium flags, space-separated
//   BENCH_SKIP_BUILD   "true" to reuse an existing storybook-static/
//   BENCH_FILTER       only shoot story IDs containing this substring (local testing)
//   BENCH_OUT          JSON result path (default bench-result.json)
import { readFileSync, realpathSync, writeFileSync } from "node:fs";
import { availableParallelism, totalmem } from "node:os";
import { monitorEventLoopDelay } from "node:perf_hooks";
import { createRequire } from "node:module";
import { buildStorybook } from "../node_modules/@coder/pixel-storybook/build/build.js";
import { config, configure } from "../node_modules/@coder/pixel-storybook/build/config.js";
import { defaultShotConcurrency } from "../node_modules/@coder/pixel-storybook/build/concurrency.js";
import { collectStories, generateStorybookShotItems } from "../node_modules/@coder/pixel-storybook/build/crawler/storybook.js";
import { launchStaticWebServer } from "../node_modules/@coder/pixel-storybook/build/crawler/utils.js";
import { takeScreenShots } from "../node_modules/@coder/pixel-storybook/build/shots/shots.js";
import { getBrowserType } from "../node_modules/@coder/pixel-storybook/build/utils.js";
import { cpuModel, startProcSampler } from "../../.github/scripts/pixel-bench-procs.mjs";

globalThis.fetch = () => {
	throw new Error("pixel bench: network access is disabled");
};

// Patch the playwright-core instance pixel-storybook uses so extra flags reach
// its launchBrowser().
const pixelRequire = createRequire(
	realpathSync(
		new URL("../node_modules/@coder/pixel-storybook/build/utils.js", import.meta.url),
	),
);
const { chromium } = pixelRequire("playwright-core");
const extraArgs = (process.env.BENCH_CHROME_ARGS ?? "").split(/\s+/).filter(Boolean);
const executablePath = process.env.BENCH_CHROME_PATH || undefined;
if (extraArgs.length > 0 || executablePath) {
	const launch = chromium.launch.bind(chromium);
	chromium.launch = (options = {}) =>
		launch({ ...options, executablePath, args: [...(options.args ?? []), ...extraArgs] });
}

const readCpu = () => {
	const [, ...fields] = readFileSync("/proc/stat", "utf8").split("\n")[0].trim().split(/\s+/);
	const n = fields.map(Number);
	const idle = n[3] + n[4];
	const total = n.slice(0, 8).reduce((a, b) => a + b, 0);
	return { idle, total, steal: n[7] };
};
const memAvailable = () => {
	const m = readFileSync("/proc/meminfo", "utf8").match(/MemAvailable:\s+(\d+)/);
	return m ? Number(m[1]) * 1024 : 0;
};

const now = () => performance.now();
process.env.PIXEL_KEY ||= "pixel-bench-no-upload";
await configure();
const requested = Number(process.env.BENCH_CONCURRENCY ?? "0");
const concurrency = requested === 0 ? defaultShotConcurrency() : requested;
const browsers = Math.max(1, Number(process.env.BENCH_BROWSERS ?? "1"));

const result = {
	engine: "0.3.0",
	runner: process.env.BENCH_RUNNER ?? "local",
	rep: process.env.BENCH_REP ?? "",
	cpus: availableParallelism(),
	cpuModel: cpuModel(),
	memGiB: Math.round(totalmem() / 2 ** 30),
	concurrency,
	browsers,
	chromeArgs: extraArgs.join(" "),
};

let t = now();
if (process.env.BENCH_SKIP_BUILD !== "true") {
	await buildStorybook(config.storybook.buildCommand, config.storybook.outputDirectory);
}
result.buildSec = (now() - t) / 1000;

const { server, url } = await launchStaticWebServer(config.storybook.outputDirectory);
t = now();
const collection = await collectStories(url);
let items = generateStorybookShotItems(url, collection.stories, {
	browsers: config.matrix.browsers,
	viewports: config.matrix.viewports,
	themes: config.matrix.themes,
	colorSchemes: config.matrix.colorSchemes ?? [],
});
if (process.env.BENCH_FILTER) {
	items = items.filter((i) => i.id.includes(process.env.BENCH_FILTER));
}
result.collectSec = (now() - t) / 1000;
result.stories = collection.stories.length;
result.shots = items.length;

const counts = { failed: 0, noImage: 0, unstable: 0, timeout: 0 };
const failedIds = [];
const unstableIds = [];
const render = {};
const stability = {};
const shotSecs = [];
let done = 0;
const onShot = async (item) => {
	done++;
	const r = item.render?.status ?? "timeout";
	const s = item.stabilization?.status ?? "none";
	render[r] = (render[r] ?? 0) + 1;
	stability[s] = (stability[s] ?? 0) + 1;
	if (!item.image) counts.noImage++;
	if (r !== "rendered" || !item.image) {
		counts.failed++;
		failedIds.push(`${item.id}:${r}`);
	}
	if (r === "timeout") counts.timeout++;
	if (s !== "stable") {
		counts.unstable++;
		unstableIds.push(`${item.id}:${s}`);
	}
	const timing = item.timing ?? [];
	if (timing.length > 0) shotSecs.push(timing[timing.length - 1].timeMs / 1000);
};

const lag = monitorEventLoopDelay({ resolution: 20 });
lag.enable();
const cpuStart = readCpu();
let minMem = memAvailable();
const busy = [];
let prev = cpuStart;
const sampler = setInterval(() => {
	const c = readCpu();
	busy.push(1 - (c.idle - prev.idle) / (c.total - prev.total || 1));
	prev = c;
	minMem = Math.min(minMem, memAvailable());
}, 2000);

// The capture loop reads config.shotConcurrency, so each Chromium instance
// gets an equal share of the total.
config.shotConcurrency = Math.max(1, Math.round(concurrency / browsers));
const groups = Array.from({ length: browsers }, () => []);
items.forEach((item, i) => groups[i % browsers].push(item));
const progress = setInterval(() => {
	console.error(`pixel bench: ${done}/${items.length} shots, ${((now() - t) / 1000).toFixed(0)}s`);
}, 30_000);
t = now();
const nodeCpuStart = process.cpuUsage();
const stopProcs = startProcSampler();
await Promise.all(groups.map((g) => takeScreenShots(g, getBrowserType("chrome"), onShot)));
result.shotsSec = (now() - t) / 1000;
result.procs = stopProcs();
const nodeCpu = process.cpuUsage(nodeCpuStart);
result.nodeCores = (nodeCpu.user + nodeCpu.system) / 1e6 / result.shotsSec;
clearInterval(progress);
clearInterval(sampler);
lag.disable();
server.close();

const cpuEnd = readCpu();
result.shotsPerSec = items.length / result.shotsSec;
result.cpuBusyAvg = 1 - (cpuEnd.idle - cpuStart.idle) / (cpuEnd.total - cpuStart.total);
result.cpuBusyP90 = busy.sort((a, b) => a - b)[Math.floor(busy.length * 0.9)] ?? null;
result.stealFrac = (cpuEnd.steal - cpuStart.steal) / (cpuEnd.total - cpuStart.total);
result.minMemAvailGiB = minMem / 2 ** 30;
result.eventLoopLagP99Ms = lag.percentile(99) / 1e6;
result.eventLoopLagMaxMs = lag.max / 1e6;
shotSecs.sort((a, b) => a - b);
result.shotSecP50 = shotSecs[Math.floor(shotSecs.length * 0.5)] ?? null;
result.shotSecP95 = shotSecs[Math.floor(shotSecs.length * 0.95)] ?? null;
Object.assign(result, counts, { render, stability, failedIds, unstableIds });

const out = process.env.BENCH_OUT ?? "bench-result.json";
writeFileSync(out, `${JSON.stringify(result, null, 2)}\n`);
console.log(`PIXEL_BENCH ${JSON.stringify(result)}`);
