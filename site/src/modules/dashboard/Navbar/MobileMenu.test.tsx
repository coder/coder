import { includeOrigin } from "./MobileMenu";

const mockOrigin = "https://example.com";

describe("support link", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("should include origin if target starts with '/'", () => {
		vi.stubGlobal("location", { origin: mockOrigin });

		expect(includeOrigin("/test")).toBe(`${mockOrigin}/test`);
		expect(includeOrigin("/path/to/resource")).toBe(
			`${mockOrigin}/path/to/resource`,
		);
	});

	it("should return the target unchanged if it does not start with '/'", () => {
		expect(includeOrigin(`${mockOrigin}/page`)).toBe(`${mockOrigin}/page`);
		expect(includeOrigin("../relative/path")).toBe("../relative/path");
		expect(includeOrigin("relative/path")).toBe("relative/path");
	});
});
