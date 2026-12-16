// pixel-storybook 0.3.0 reports failed builds to the Pixel platform but its
// CLI always exits 0, which keeps the CI job green. The runner decides the
// build verdict internally (failed snapshots, report errors, upload
// failures) and only reveals it in its final PATCH to the platform, so
// observe that request and mirror the verdict into the exit code. The
// package export map hides the internal modules, so they are imported by
// file path. Drop this wrapper once the CLI can exit nonzero on failure.
//
// The wrapper also retries Pixel API calls that fail with a 5xx response or a
// network error for longer than the runner's own ~6s of retries, because the
// platform returns bursts of HTTP 500 while a build is starting. When the
// build fails, it prints which snapshots failed and why, since the runner only
// logs those details inline among thousands of progress lines.
import {
	config,
	configure,
} from "../node_modules/@coder/pixel-storybook/build/config.js";
import { run } from "../node_modules/@coder/pixel-storybook/build/runner.js";

// Delays before each extra attempt. The runner makes up to three attempts of
// its own on top of these, so a persistent outage costs about two minutes per
// call before the runner gives up on it.
const retryDelaysMs = [5_000, 10_000, 20_000];

let buildStatus;
// Keyed by snapshot name because the runner may report a snapshot again
// after a failed request.
const failedSnapshots = new Map();
const failedRequests = [];

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const realFetch = globalThis.fetch;
globalThis.fetch = async (url, init) => {
	const urlString = String(url);
	const isPixelApi = urlString.startsWith(
		`${config.platformAccessUrl.replace(/\/+$/, "")}/api/`,
	);
	if (!isPixelApi) {
		return realFetch(url, init);
	}
	const method = init?.method ?? "GET";
	const path = new URL(urlString).pathname;
	let request = `${method} ${path}`;
	if (method === "PATCH" && path.endsWith("/api/build")) {
		buildStatus = JSON.parse(String(init.body)).status;
	}
	if (method === "POST" && path.endsWith("/api/snapshot")) {
		const snapshot = JSON.parse(String(init.body));
		request = `${request} (${snapshot.name})`;
		if (snapshot.outcome === "fail") {
			failedSnapshots.set(snapshot.name, snapshot.logs ?? "");
		}
	}

	for (let attempt = 0; ; attempt++) {
		const lastAttempt = attempt === retryDelaysMs.length;
		let res;
		try {
			res = await realFetch(url, init);
		} catch (error) {
			if (lastAttempt) {
				failedRequests.push(`${request}: ${error}`);
				throw error;
			}
			console.warn(
				`pixel: ${request} failed (${error}), retrying in ${retryDelaysMs[attempt]}ms`,
			);
			await sleep(retryDelaysMs[attempt]);
			continue;
		}
		if (res.ok) {
			return res;
		}
		// Clone so the runner can still read the body it receives.
		const body = (await res.clone().text()).slice(0, 500);
		if (res.status < 500 || lastAttempt) {
			failedRequests.push(`${request}: HTTP ${res.status} ${body}`);
			return res;
		}
		console.warn(
			`pixel: ${request} returned HTTP ${res.status} (${body}), retrying in ${retryDelaysMs[attempt]}ms`,
		);
		await sleep(retryDelaysMs[attempt]);
	}
};

const reportFailures = () => {
	console.error(
		`pixel: build finished with status ${buildStatus ?? "unknown"}`,
	);
	if (failedSnapshots.size > 0) {
		console.error(
			`pixel: ${failedSnapshots.size} snapshot(s) failed to render:`,
		);
		for (const [name, logs] of failedSnapshots) {
			console.error(`  - ${name}`);
			const errors = logs
				.split("\n")
				.filter((line) => line.startsWith("[error]"));
			for (const line of errors.slice(0, 5)) {
				console.error(`      ${line.slice(0, 300)}`);
			}
		}
	}
	if (failedRequests.length > 0) {
		console.error(`pixel: ${failedRequests.length} API request(s) failed:`);
		for (const request of failedRequests) {
			console.error(`  - ${request}`);
		}
	}
};

await configure();
try {
	await run();
} finally {
	// Runs even when the runner throws so an aborted build still says why.
	if (buildStatus !== "complete") {
		reportFailures();
		process.exitCode = 1;
	}
}
