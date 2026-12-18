// Temporary benchmark for the pixel-storybook 0.4 canary capture path. Run
// from site/ after installing the canary. Builds Storybook like the report
// command does, then runs `pixel-storybook capture`, which never talks to the
// Pixel platform and, with PIXEL_CACHE_MODE unset, captures every story.
import { spawn } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import { availableParallelism, totalmem } from "node:os";

const readCpu = () => {
	const [, ...fields] = readFileSync("/proc/stat", "utf8").split("\n")[0].trim().split(/\s+/);
	const n = fields.map(Number);
	return { idle: n[3] + n[4], total: n.slice(0, 8).reduce((a, b) => a + b, 0), steal: n[7] };
};

const run = (cmd, args, onStderr) =>
	new Promise((resolve, reject) => {
		const child = spawn(cmd, args, { stdio: ["ignore", "pipe", "pipe"] });
		child.stdout.on("data", (d) => process.stdout.write(d));
		child.stderr.on("data", (d) => {
			process.stderr.write(d);
			onStderr?.(d.toString());
		});
		child.on("error", reject);
		child.on("close", (code) => (code === 0 ? resolve() : reject(new Error(`${cmd} exited ${code}`))));
	});

const config = JSON.parse(
	readFileSync("pixel.jsonc", "utf8").replace(/^\s*\/\/.*$/gm, ""),
);
const concurrency = process.env.BENCH_CONCURRENCY ?? "0";
const result = {
	engine: "0.4-canary",
	runner: process.env.BENCH_RUNNER ?? "local",
	rep: process.env.BENCH_REP ?? "",
	cpus: availableParallelism(),
	memGiB: Math.round(totalmem() / 2 ** 30),
	concurrency: concurrency === "0" ? Math.max(1, Math.floor(availableParallelism() / 2)) : Number(concurrency),
	browsers: 1,
	chromeArgs: "",
};

let t = performance.now();
await run("sh", ["-c", config.storybook.buildCommand]);
result.buildSec = (performance.now() - t) / 1000;

const args = ["exec", "pixel-storybook", "capture", "--json-summary", "/tmp/pixel-summary.json"];
if (concurrency !== "0") args.push("--concurrency", concurrency);
if (process.env.BENCH_FILTER) args.push(process.env.BENCH_FILTER);
let totals = "";
const cpuStart = readCpu();
t = performance.now();
await run("pnpm", args, (s) => {
	const m = s.match(/Captured \d+ snapshots in [\d.]+s[^\n]*/);
	if (m) totals = m[0];
});
const cpuEnd = readCpu();
result.wallSec = (performance.now() - t) / 1000;
// Capture time as the CLI measures it, excluding browser launch and discovery.
result.shotsSec = Number(totals.match(/in ([\d.]+)s/)?.[1] ?? result.wallSec);
result.collectSec = result.wallSec - result.shotsSec;

const { snapshots } = JSON.parse(readFileSync("/tmp/pixel-summary.json", "utf8"));
result.shots = snapshots.length;
result.shotsPerSec = snapshots.length / result.shotsSec;
result.failed = snapshots.filter((s) => s.outcome === "fail").length;
result.unstable = snapshots.filter((s) => s.outcome === "pass" && !s.stable).length;
result.timeout = snapshots.filter((s) => s.warnings?.some((w) => w.includes("didn't finish rendering"))).length;
result.noImage = snapshots.filter((s) => !s.pixelsSha256).length;
result.cpuBusyAvg = 1 - (cpuEnd.idle - cpuStart.idle) / (cpuEnd.total - cpuStart.total);
result.stealFrac = (cpuEnd.steal - cpuStart.steal) / (cpuEnd.total - cpuStart.total);
result.totals = totals;
result.failedIds = snapshots.filter((s) => s.outcome === "fail").map((s) => s.storyId).slice(0, 50);
result.unstableIds = snapshots.filter((s) => s.outcome === "pass" && !s.stable).map((s) => s.storyId).slice(0, 50);

writeFileSync(process.env.BENCH_OUT ?? "bench-result.json", `${JSON.stringify(result, null, 2)}\n`);
console.log(`PIXEL_BENCH ${JSON.stringify(result)}`);
