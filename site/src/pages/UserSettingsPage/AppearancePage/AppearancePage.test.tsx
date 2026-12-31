import {
	renderWithAuth,
	waitForLoaderToBeRemoved,
} from "#/testHelpers/renderHelpers";
import AppearancePage from "./AppearancePage";

test("sets a page title that identifies the page", async () => {
	renderWithAuth(<AppearancePage />);
	await waitForLoaderToBeRemoved();
	expect(document.title).toBe("Theme - Settings - Coder");
});
