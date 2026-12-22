import {
	animals,
	colors,
	NumberDictionary,
	uniqueNamesGenerator,
} from "unique-names-generator";
import { isPixel } from "#/utils/isPixel";

export const generateWorkspaceName = () => {
	if (isPixel()) {
		return "yellow-bird-23";
	}
	const numberDictionary = NumberDictionary.generate({ min: 0, max: 99 });
	return uniqueNamesGenerator({
		dictionaries: [colors, animals, numberDictionary],
		separator: "-",
		length: 3,
		style: "lowerCase",
	});
};
