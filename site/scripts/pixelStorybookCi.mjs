// pixel-storybook 0.3.0 reports failed builds to the Pixel platform but its
// CLI always exits 0, which keeps the CI job green. The runner decides the
// build verdict internally (failed snapshots, report errors, upload
// failures) and only reveals it in its final PATCH to the platform, so
// observe that request and mirror the verdict into the exit code. The
// package export map hides the internal modules, so they are imported by
// file path. Drop this wrapper once the CLI can exit nonzero on failure.
//
// Pixel API calls get a longer retry window than the runner's own because the
// platform returns bursts of HTTP 500.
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

const realFetch = globalThis.fetch;

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const apiBaseUrl = () => `${config.platformAccessUrl.replace(/\/+$/, "")}/api/`;

// Watch the requests that carry the build verdict and snapshot outcomes. Each
// observer returns extra detail for the request's log label.
const observers = {
	"PATCH build": (body) => {
		buildStatus = body.status;
		return "";
	},
	"POST snapshot": (body) => {
		if (body.outcome === "fail") {
			failedSnapshots.set(body.name, body.logs ?? "");
		}
		return ` (${body.name})`;
	},
};

const describeRequest = (endpoint, init) => {
	const method = init?.method ?? "GET";
	const observe = observers[`${method} ${endpoint}`];
	const detail = observe ? observe(JSON.parse(String(init.body))) : "";
	return `${method} /api/${endpoint}${detail}`;
};

// Returns the response for the runner, or undefined when the request should
// be retried after retryDelay. The last attempt has no retryDelay.
const checkResponse = async (res, request, retryDelay) => {
	if (res.ok) {
		return res;
	}
	// Clone so the runner can still read the body it receives.
	const body = (await res.clone().text()).slice(0, 500);
	if (res.status < 500 || retryDelay === undefined) {
		failedRequests.push(`${request}: HTTP ${res.status} ${body}`);
		return res;
	}
	console.warn(
		`pixel: ${request} returned HTTP ${res.status} (${body}), retrying in ${retryDelay}ms`,
	);
	return undefined;
};

const attemptFetch = async (url, init, request, retryDelay) => {
	let res;
	try {
		res = await realFetch(url, init);
	} catch (error) {
		if (retryDelay === undefined) {
			failedRequests.push(`${request}: ${error}`);
			throw error;
		}
		console.warn(
			`pixel: ${request} failed (${error}), retrying in ${retryDelay}ms`,
		);
		return undefined;
	}
	return checkResponse(res, request, retryDelay);
};

const fetchWithRetry = async (url, init, request) => {
	for (const retryDelay of retryDelaysMs) {
		const res = await attemptFetch(url, init, request, retryDelay);
		if (res) {
			return res;
		}
		await sleep(retryDelay);
	}
	return attemptFetch(url, init, request, undefined);
};

globalThis.fetch = (url, init) => {
	const urlString = String(url);
	const base = apiBaseUrl();
	if (!urlString.startsWith(base)) {
		return realFetch(url, init);
	}
	const request = describeRequest(urlString.slice(base.length), init);
	return fetchWithRetry(url, init, request);
};

const reportFailedSnapshots = () => {
	if (failedSnapshots.size === 0) {
		return;
	}
	console.error(`pixel: ${failedSnapshots.size} snapshot(s) failed to render:`);
	for (const [name, logs] of failedSnapshots) {
		console.error(`  - ${name}`);
		const errors = logs
			.split("\n")
			.filter((line) => line.startsWith("[error]"));
		for (const line of errors.slice(0, 5)) {
			console.error(`      ${line.slice(0, 300)}`);
		}
	}
};

const reportFailedRequests = () => {
	if (failedRequests.length === 0) {
		return;
	}
	console.error(`pixel: ${failedRequests.length} API request(s) failed:`);
	for (const request of failedRequests) {
		console.error(`  - ${request}`);
	}
};

await configure();
try {
	await run();
} finally {
	// Report the verdict even when the runner aborts.
	if (buildStatus !== "complete") {
		console.error(
			`pixel: build finished with status ${buildStatus ?? "unknown"}`,
		);
		reportFailedSnapshots();
		reportFailedRequests();
		process.exitCode = 1;
	}
}
