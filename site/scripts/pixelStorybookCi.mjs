// pixel-storybook 0.3.0 reports failed builds to the Pixel platform but its
// CLI always exits 0, which keeps the CI job green. The runner decides the
// build verdict internally (failed snapshots, report errors, upload
// failures) and only reveals it in its final PATCH to the platform, so
// observe that request and mirror the verdict into the exit code. The
// package export map hides the internal modules, so they are imported by
// file path. Drop this wrapper once the CLI can exit nonzero on failure.
//
// Pixel answers some snapshot reports with HTTP 5xx even after the client's
// retries. Auto-review builds (pushes to main) only refresh the baseline, so
// there a build whose only failures are such reports passes with a warning
// that names the unreported snapshots. Other builds stay strict, because a
// missing snapshot hides a visual diff from the reviewer. The runner aborts
// after 10 report failures, which caps how many snapshots this tolerates.
import { configure } from "../node_modules/@coder/pixel-storybook/build/config.js";
import { run } from "../node_modules/@coder/pixel-storybook/build/runner.js";

let buildStatus;
let snapshotCount;
// The client retries a request by passing the same init object to fetch
// again, so each entry ends up with the result of the last attempt.
const reports = new Map();
const uploads = new Map();
const realFetch = globalThis.fetch;
globalThis.fetch = async (url, init) => {
	const method = init?.method;
	const path = String(url);
	if (method === "PATCH" && path.endsWith("/api/build")) {
		buildStatus = JSON.parse(String(init.body)).status;
	} else if (method === "POST" && path.endsWith("/build")) {
		snapshotCount = JSON.parse(String(init.body)).snapshotCount;
	}
	let res;
	try {
		res = await realFetch(url, init);
		return res;
	} finally {
		if (method === "POST" && path.endsWith("/api/snapshot")) {
			const { name, outcome } = JSON.parse(String(init.body));
			reports.set(init, {
				name,
				outcome,
				ok: res?.ok === true,
				serverError: res?.status >= 500,
			});
		} else if (method === "POST" && path.endsWith("/api/blob")) {
			uploads.set(init, res?.ok === true);
		}
	}
};

const { autoReview } = await configure();
await run();

if (buildStatus !== "complete") {
	const results = [...reports.values()];
	const unreported = results.filter((r) => r.serverError).map((r) => r.name);
	// The runner also fails the build for a story that failed to render or
	// was never captured, for any other report error, and for a failed upload.
	const onlyServerErrors =
		buildStatus === "failed" &&
		unreported.length > 0 &&
		results.length === snapshotCount &&
		results.every((r) => r.outcome === "pass" && (r.ok || r.serverError)) &&
		[...uploads.values()].every(Boolean);
	if (autoReview && onlyServerErrors) {
		console.log(
			`::warning title=Pixel snapshots unreported::Pixel answered HTTP 5xx for ${unreported.length} of ${snapshotCount} snapshots, so it may keep older baselines for: ${unreported.join(", ")}`,
		);
	} else {
		console.error(
			`pixel: build finished with status ${buildStatus ?? "unknown"}`,
		);
		process.exitCode = 1;
	}
}
