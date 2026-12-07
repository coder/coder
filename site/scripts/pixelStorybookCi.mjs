// pixel-storybook 0.3.0 reports failed builds to the Pixel platform but its
// CLI always exits 0, which keeps the CI job green. The runner decides the
// build verdict internally (failed snapshots, report errors, upload
// failures) and only reveals it in its final PATCH to the platform, so
// observe that request and mirror the verdict into the exit code. The
// package export map hides the internal modules, so they are imported by
// file path. Drop this wrapper once the CLI can exit nonzero on failure.
//
// Pixel can answer snapshot reports with HTTP 5xx even after retries.
// Auto-review builds (main) only refresh the baseline, so they pass with a
// warning when those are the only failures. Other builds stay strict,
// because a missing snapshot hides a visual diff from the reviewer.
import { configure } from "../node_modules/@coder/pixel-storybook/build/config.js";
import { run } from "../node_modules/@coder/pixel-storybook/build/runner.js";

let buildStatus;
// The client retries a request by passing the same init object to fetch
// again, so each entry ends up with the result of the last attempt.
const reports = new Map();
const uploads = new Map();
const realFetch = globalThis.fetch;
globalThis.fetch = async (url, init) => {
	const method = init?.method;
	const href = String(url);
	if (method === "PATCH" && href.endsWith("/api/build")) {
		buildStatus = JSON.parse(String(init.body)).status;
	}
	let res;
	try {
		res = await realFetch(url, init);
		return res;
	} finally {
		if (method === "POST" && href.endsWith("/api/snapshot")) {
			const { name, outcome } = JSON.parse(String(init.body));
			reports.set(init, {
				name,
				outcome,
				ok: res?.ok === true,
				serverError: res !== undefined && res.status >= 500,
			});
		} else if (method === "POST" && href.endsWith("/api/blob")) {
			uploads.set(init, res?.ok === true);
		}
	}
};

const { autoReview } = await configure();
const shots = await run();

if (buildStatus !== "complete") {
	const results = [...reports.values()];
	const unreported = results.filter((r) => r.serverError).map((r) => r.name);
	// The runner also fails the build for a story that failed to render or
	// was never captured, for any other report error, and for a failed upload.
	// It throws instead once more than 10 reports fail.
	const onlyServerErrors =
		unreported.length > 0 &&
		results.length === shots.length &&
		results.every((r) => r.outcome === "pass" && (r.ok || r.serverError)) &&
		[...uploads.values()].every(Boolean);
	if (autoReview && onlyServerErrors) {
		// Escape data the way escapeData does in
		// https://github.com/actions/toolkit/blob/main/packages/core/src/command.ts.
		const message =
			`Pixel answered HTTP 5xx for ${unreported.length} of ${shots.length} snapshots, so it may keep older baselines for: ${unreported.join(", ")}`
				.replace(/%/g, "%25")
				.replace(/\r/g, "%0D")
				.replace(/\n/g, "%0A");
		console.log(`::warning title=Pixel snapshots unreported::${message}`);
	} else {
		console.error(
			`pixel: build finished with status ${buildStatus ?? "unknown"}`,
		);
		process.exitCode = 1;
	}
}
