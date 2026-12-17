import type { FoundationOutput } from "#/api/typesGenerated";

/** Writes a Terraform type, given as JSON, as Terraform writes it. */
export const formatOutputType = (type: unknown): string => {
	if (type === "dynamic") {
		return "any";
	}
	if (typeof type === "string") {
		return type;
	}
	if (!Array.isArray(type)) {
		return JSON.stringify(type);
	}

	const [kind, element, optional] = type;
	switch (kind) {
		case "list":
		case "map":
		case "set":
			return `${kind}(${formatOutputType(element)})`;
		case "tuple":
			return Array.isArray(element)
				? `tuple([${element.map(formatOutputType).join(", ")}])`
				: JSON.stringify(type);
		case "object": {
			if (typeof element !== "object" || element === null) {
				return JSON.stringify(type);
			}
			const optionalNames: unknown[] = Array.isArray(optional) ? optional : [];
			const attributes = Object.entries(element).map(([name, attribute]) => {
				const written = formatOutputType(attribute);
				return optionalNames.includes(name)
					? `${name} = optional(${written})`
					: `${name} = ${written}`;
			});
			return `object({ ${attributes.join(", ")} })`;
		}
		default:
			return JSON.stringify(type);
	}
};

/**
 * What an output's value cell shows: the pill of a sensitive output, else its
 * value, a string as it is and any other value as JSON.
 */
export const outputValueCell = (
	output: FoundationOutput,
): { type: "sensitive" } | { type: "value"; text: string } => {
	if (output.sensitive) {
		return { type: "sensitive" };
	}
	return {
		type: "value",
		text:
			typeof output.value === "string"
				? output.value
				: JSON.stringify(output.value),
	};
};
