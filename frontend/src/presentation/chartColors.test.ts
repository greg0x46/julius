import { expect, it } from "vitest";
import { categoryColor, uncategorizedColor } from "./chartColors";
import { hexToOklab, oklabDistance } from "./oklab";
import tokens from "../theme/tokens.json";

const { categoryViolet, success, error: danger } = tokens.colors;

it.each(["light", "dark"] as const)("keeps forty category colours visibly different in the %s theme", (theme) => {
  const labs = Array.from({ length: 40 }, (_, index) => {
    const color = categoryColor(index);
    return hexToOklab(color.startsWith("var(") ? categoryViolet[theme] : color);
  });
  const closest = Math.min(...labs.flatMap((lab, i) => labs.slice(i + 1).map((other) => oklabDistance(lab, other))));
  const neighbours = Math.min(...labs.slice(1).map((lab, i) => oklabDistance(lab, labs[i])));
  expect(closest).toBeGreaterThan(5);
  expect(neighbours).toBeGreaterThan(15);
  for (const meaning of [success[theme], danger[theme], uncategorizedColor]) {
    const reserved = hexToOklab(meaning);
    expect(Math.min(...labs.map((lab) => oklabDistance(lab, reserved)))).toBeGreaterThan(5);
  }
});

it("returns the same colour for an index whatever was asked before", () => {
  const late = categoryColor(60);
  expect(categoryColor(20)).toBe(categoryColor(20));
  expect(categoryColor(60)).toBe(late);
});
