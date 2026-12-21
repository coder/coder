import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createRef, useState } from "react";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { WorkspaceIframe } from "./WorkspaceAppFrame";

type Violation = Partial<
	Pick<
		SecurityPolicyViolationEvent,
		"effectiveDirective" | "disposition" | "blockedURI" | "sourceFile"
	>
>;

const appSrc =
	"https://code-server--main--workspace--alice.apps.example.com:8443/?folder=/home/coder";
const pathAppSrc = "/@alice/workspace.main/apps/code-server/";

// jsdom has no SecurityPolicyViolationEvent constructor.
function reportViolation(violation: Violation) {
	const event = Object.assign(new Event("securitypolicyviolation"), {
		effectiveDirective: "frame-src",
		disposition: "enforce",
		blockedURI: new URL(appSrc).origin,
		originalPolicy: "frame-src 'self'; report-uri /api/v2/csp/reports",
		sourceFile: `${location.origin}/assets/index.js`,
		...violation,
	});
	act(() => {
		document.dispatchEvent(event);
	});
}

describe("WorkspaceIframe", () => {
	const cases: {
		name: string;
		src: string;
		violation: Violation;
		keepsFrame: boolean;
	}[] = [
		{
			name: "removes the frame when a policy blocks its origin",
			src: appSrc,
			violation: {},
			keepsFrame: false,
		},
		{
			name: "removes the frame when a policy blocks its URL",
			src: `${pathAppSrc}#readme`,
			violation: { blockedURI: `${location.origin}${pathAppSrc}` },
			keepsFrame: false,
		},
		{
			name: "keeps the frame when a policy blocks another URL on its origin",
			src: pathAppSrc,
			violation: {
				blockedURI: `${location.origin}/@alice/workspace.main/apps/jupyter/`,
			},
			keepsFrame: true,
		},
		{
			name: "keeps the frame when a policy blocks another origin",
			src: appSrc,
			violation: { blockedURI: "https://other.apps.example.com:8443" },
			keepsFrame: true,
		},
		{
			name: "keeps the frame when the policy is report-only",
			src: appSrc,
			violation: { disposition: "report" },
			keepsFrame: true,
		},
		{
			name: "keeps the frame when the policy blocks another directive",
			src: appSrc,
			violation: { effectiveDirective: "img-src" },
			keepsFrame: true,
		},
		{
			name: "keeps the frame when the report names no script",
			src: appSrc,
			violation: { sourceFile: "" },
			keepsFrame: true,
		},
		{
			name: "keeps the frame when the report names a script of another origin",
			src: appSrc,
			violation: { sourceFile: `${new URL(appSrc).origin}/main.js` },
			keepsFrame: true,
		},
	];

	it.each(cases)("$name", async ({ src, violation, keepsFrame }) => {
		const ref = createRef<HTMLIFrameElement>();
		renderWithAuth(<WorkspaceIframe ref={ref} src={src} title="App" />);
		await waitFor(() => expect(ref.current).not.toBeNull());
		const frame = ref.current;

		reportViolation(violation);

		expect(ref.current).toBe(keepsFrame ? frame : null);
	});

	it("frames another app after a block", async () => {
		const ref = createRef<HTMLIFrameElement>();
		renderWithAuth(<AppSwitcher frameRef={ref} />);
		await waitFor(() => expect(ref.current).not.toBeNull());
		reportViolation({});

		await userEvent.click(
			screen.getByRole("button", { name: "Open another app" }),
		);

		expect(ref.current).not.toBeNull();
	});
});

type AppSwitcherProps = {
	frameRef: React.RefObject<HTMLIFrameElement | null>;
};

const AppSwitcher: React.FC<AppSwitcherProps> = ({ frameRef }) => {
	const [src, setSrc] = useState(appSrc);
	return (
		<>
			<button type="button" onClick={() => setSrc(pathAppSrc)}>
				Open another app
			</button>
			<WorkspaceIframe ref={frameRef} src={src} title="App" />
		</>
	);
};
