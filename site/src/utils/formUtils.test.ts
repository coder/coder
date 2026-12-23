import type { FormikContextType } from "formik/dist/types";
import { ValidationError } from "yup";
import { mockApiError } from "#/testHelpers/entities";
import { getFormHelpers, nameValidator, onChangeTrimmed } from "./formUtils";

type TestType = {
	untouchedGoodField: string;
	untouchedBadField: string;
	touchedGoodField: string;
	touchedBadField: string;
	maxLengthOk: string;
	maxLengthClose: string;
	maxLengthOver: string;
};

const mockHandleChange = vi.fn();

// oxlint-disable-next-line quality/no-chained-type-assertions -- Partial form with only the members these helpers read.
const form = {
	errors: {
		untouchedGoodField: undefined,
		untouchedBadField: "oops!",
		touchedGoodField: undefined,
		touchedBadField: "oops!",
		maxLengthOk: undefined,
		maxLengthClose: undefined,
		maxLengthOver: undefined,
	},
	touched: {
		untouchedGoodField: false,
		untouchedBadField: false,
		touchedGoodField: true,
		touchedBadField: true,
		maxLengthOk: false,
		maxLengthClose: false,
		maxLengthOver: false,
	},
	values: {
		untouchedGoodField: "",
		untouchedBadField: "",
		touchedGoodField: "",
		touchedBadField: "",
		maxLengthOk: "",
		maxLengthClose: "a".repeat(32),
		maxLengthOver: "a".repeat(33),
	},
	handleChange: mockHandleChange,
	handleBlur: vi.fn(),
	getFieldProps: (name: keyof TestType) => {
		return {
			name,
			onBlur: vi.fn(),
			onChange: vi.fn(),
			value: form.values[name] ?? "",
		};
	},
} as unknown as FormikContextType<TestType>;

const nameSchema = nameValidator("name");

describe("form util functions", () => {
	describe("getFormHelpers", () => {
		describe("without API errors", () => {
			const getFieldHelpers = getFormHelpers<TestType>(form);
			const untouchedGoodResult = getFieldHelpers("untouchedGoodField");
			const untouchedBadResult = getFieldHelpers("untouchedBadField");
			const touchedGoodResult = getFieldHelpers("touchedGoodField");
			const touchedBadResult = getFieldHelpers("touchedBadField");
			const maxLengthOk = getFieldHelpers("maxLengthOk", {
				maxLength: 32,
			});
			const maxLengthClose = getFieldHelpers("maxLengthClose", {
				maxLength: 32,
			});
			const maxLengthOver = getFieldHelpers("maxLengthOver", {
				maxLength: 32,
			});
			it("populates the 'field props'", () => {
				expect(untouchedGoodResult.name).toEqual("untouchedGoodField");
				expect(untouchedGoodResult.onBlur).toBeDefined();
				expect(untouchedGoodResult.onChange).toBeDefined();
				expect(untouchedGoodResult.value).toBeDefined();
			});
			it("sets the id to the name", () => {
				expect(untouchedGoodResult.id).toEqual("untouchedGoodField");
			});
			it("sets error to true if touched and invalid", () => {
				expect(untouchedGoodResult.error).toBeFalsy();
				expect(untouchedBadResult.error).toBeFalsy();
				expect(touchedGoodResult.error).toBeFalsy();
				expect(touchedBadResult.error).toBeTruthy();
			});
			it("sets helperText to the error message if touched and invalid", () => {
				expect(untouchedGoodResult.helperText).toBeUndefined();
				expect(untouchedBadResult.helperText).toBeUndefined();
				expect(touchedGoodResult.helperText).toBeUndefined();
				expect(touchedBadResult.helperText).toEqual("oops!");
			});
			it("allows short entries", () => {
				expect(maxLengthOk.error).toBe(false);
				expect(maxLengthOk.helperText).toBeUndefined();
			});
			it("warns on entries close to the limit", () => {
				expect(maxLengthClose.error).toBe(false);
				expect(maxLengthClose.helperText).toBeDefined();
			});
			it("reports an error for entries that are too long", () => {
				expect(maxLengthOver.error).toBe(true);
				expect(maxLengthOver.helperText).toBeDefined();
			});
			it("measures the length with measureLength when given", () => {
				const measured = getFieldHelpers("maxLengthOver", {
					maxLength: 32,
					measureLength: (value) => value.length - 1,
				});
				expect(measured.error).toBe(false);
				expect(measured.helperText).toBe(
					"This cannot be longer than 32 characters. (32/32)",
				);
			});
		});
		describe("with API errors", () => {
			it("shows an error if there is only an API error", () => {
				const getFieldHelpers = getFormHelpers<TestType>(
					form,
					mockApiError({
						validations: [
							{
								field: "touchedGoodField",
								detail: "API error!",
							},
						],
					}),
				);
				const result = getFieldHelpers("touchedGoodField");
				expect(result.error).toBeTruthy();
				expect(result.helperText).toEqual("API error!");
			});
			it("shows an error if there is only a validation error", () => {
				const getFieldHelpers = getFormHelpers<TestType>(form, {});
				const result = getFieldHelpers("touchedBadField");
				expect(result.error).toBeTruthy();
				expect(result.helperText).toEqual("oops!");
			});
			it("shows the API error if both are present", () => {
				const getFieldHelpers = getFormHelpers<TestType>(
					form,
					mockApiError({
						validations: [
							{
								field: "touchedBadField",
								detail: "API error!",
							},
						],
					}),
				);
				const result = getFieldHelpers("touchedBadField");
				expect(result.error).toBeTruthy();
				expect(result.helperText).toEqual("API error!");
			});
		});
	});

	describe("onChangeTrimmed", () => {
		it("calls handleChange with trimmed value", () => {
			const event = {
				target: { value: " hello " },
			} as React.ChangeEvent<HTMLInputElement>;
			onChangeTrimmed<TestType>(form)(event);
			expect(mockHandleChange).toHaveBeenCalledWith({
				target: { value: "hello" },
			});
		});
	});

	describe("nameValidator with a custom limit", () => {
		const schema = nameValidator("Name", { maxLength: 255 });

		it.each([1, 32, 33, 255])("allows a %i-character name", (length) => {
			expect(schema.validateSync("a".repeat(length))).toBe("a".repeat(length));
		});

		it("rejects a 256-character name", () => {
			expect(() => schema.validateSync("a".repeat(256))).toThrow(
				"Name cannot be longer than 255 characters",
			);
		});

		it.each(["", "test group", "test_group", "東京", "-group", "group-"])(
			"rejects invalid name %j",
			(name) => {
				expect(() => schema.validateSync(name)).toThrow(ValidationError);
			},
		);
	});

	describe("nameValidator", () => {
		it("allows a 1-letter name", () => {
			const validate = () => nameSchema.validateSync("a");
			expect(validate).not.toThrow();
		});

		it("allows a 32-letter name", () => {
			const input = "a".repeat(32);
			const validate = () => nameSchema.validateSync(input);
			expect(validate).not.toThrow();
		});

		it("allows 'test-3' to be used as name", () => {
			const validate = () => nameSchema.validateSync("test-3");
			expect(validate).not.toThrow();
		});

		it("allows '3-test' to be used as a name", () => {
			const validate = () => nameSchema.validateSync("3-test");
			expect(validate).not.toThrow();
		});

		it("disallows a 33-letter name", () => {
			const input = "a".repeat(33);
			const validate = () => nameSchema.validateSync(input);
			expect(validate).toThrow("name cannot be longer than 32 characters");
		});

		it("disallows a space", () => {
			const validate = () => nameSchema.validateSync("test 3");
			expect(validate).toThrow(
				"Special characters (e.g.: !, @, #) are not supported",
			);
		});
	});
});
