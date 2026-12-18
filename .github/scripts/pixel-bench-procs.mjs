// Samples per-process and per-thread CPU from /proc during the screenshot
// phase, to find which process or thread saturates first.
import { readdirSync, readFileSync } from "node:fs";

const HZ = 100;

const read = (path) => {
	try {
		return readFileSync(path, "utf8");
	} catch {
		return undefined;
	}
};

const ticks = (stat) => {
	if (!stat) return undefined;
	const fields = stat.slice(stat.lastIndexOf(")") + 2).split(" ");
	return Number(fields[11]) + Number(fields[12]);
};

const classify = (cmdline) => {
	if (!cmdline) return undefined;
	// Chromium rewrites its argv, so arguments may be joined by spaces.
	const exe = cmdline.split(/[\0 ]/)[0] ?? "";
	if (/chrom|headless_shell/.test(exe)) {
		const type = cmdline.match(/--type=([\w-]+)/)?.[1];
		if (!type) return "browser";
		return type === "gpu-process" ? "gpu" : type;
	}
	if (/(^|\/)node$/.test(exe)) return "node";
	return undefined;
};

export const startProcSampler = (intervalMs = 2000) => {
	const entries = new Map();
	const started = performance.now();
	const sample = () => {
		for (const pid of readdirSync("/proc")) {
			if (!/^\d+$/.test(pid)) continue;
			let entry = entries.get(pid);
			if (!entry) {
				const cls = classify(read(`/proc/${pid}/cmdline`));
				if (!cls) continue;
				entry = { cls, first: undefined, last: undefined, threads: new Map() };
				entries.set(pid, entry);
			}
			const t = ticks(read(`/proc/${pid}/stat`));
			if (t === undefined) continue;
			entry.first ??= t;
			entry.last = t;
			if (entry.cls === "renderer" || entry.cls === "utility" || entry.cls === "zygote") continue;
			let tids;
			try {
				tids = readdirSync(`/proc/${pid}/task`);
			} catch {
				continue;
			}
			for (const tid of tids) {
				const tt = ticks(read(`/proc/${pid}/task/${tid}/stat`));
				if (tt === undefined) continue;
				let th = entry.threads.get(tid);
				if (!th) {
					th = { name: (read(`/proc/${pid}/task/${tid}/comm`) ?? "").trim(), first: tt, last: tt };
					entry.threads.set(tid, th);
				}
				th.last = tt;
			}
		}
	};
	sample();
	const timer = setInterval(sample, intervalMs);
	return () => {
		clearInterval(timer);
		sample();
		const sec = (performance.now() - started) / 1000;
		const cores = (e) => (e.last - e.first) / HZ / sec;
		const byClass = {};
		const threads = [];
		for (const [pid, e] of entries) {
			const c = cores(e);
			const k = byClass[e.cls] ?? { count: 0, sumCores: 0, maxCores: 0 };
			k.count++;
			k.sumCores += c;
			k.maxCores = Math.max(k.maxCores, c);
			byClass[e.cls] = k;
			for (const th of e.threads.values()) {
				threads.push({ proc: `${e.cls}:${pid}`, name: th.name, cores: cores(th) });
			}
		}
		for (const k of Object.values(byClass)) {
			k.sumCores = Number(k.sumCores.toFixed(2));
			k.maxCores = Number(k.maxCores.toFixed(2));
		}
		threads.sort((a, b) => b.cores - a.cores);
		return {
			byClass,
			topThreads: threads.slice(0, 8).map((t) => ({ ...t, cores: Number(t.cores.toFixed(2)) })),
		};
	};
};

export const cpuModel = () => read("/proc/cpuinfo")?.match(/model name\s*:\s*(.*)/)?.[1] ?? "";
