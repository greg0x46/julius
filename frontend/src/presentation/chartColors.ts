import tokens from "../theme/tokens.json";
import { colorBlindOklab, hexToOklab, oklabDistance, oklabToHex, type Oklab } from "./oklab";

// Chart colours, by the job each one does (dataviz skill: identity vs state).
//
// Balance-over-time charts (Home's "Evolução do saldo", Patrimônio)
// use the brand pair: ink for what already happened, brand green for what is
// still a forecast, and a third, cooler hue only for a simulation. They never
// borrow the income/expense green and red of the money tones — a line going
// down is not an "expense" — except the single red marker for the lowest
// balance, which is a warning and so is allowed the danger red.
export const balanceChartColor = {
  realized: "var(--color-primary)",
  projected: "var(--color-primary)",
  simulation: "var(--color-info)",
  lowest: "var(--color-danger)",
  grid: "var(--color-border)",
  axis: "var(--color-text-secondary)",
} as const;

// Categorical slots for "Por categoria". Deliberately free of the green and the
// red that mean income/expense everywhere else, so a slice never reads as
// "good" or "bad". Order validated with the dataviz skill's validator
// (adjacent-pair CVD and normal-vision separation PASS on the light surface);
// contrast against white is below 3:1 for some slots, which is why every slice
// also has a named, amount-labelled row next to the donut.
const categoryPalette = [
  "#2a78d6", // blue
  "#eb6834", // orange
  "#17a2b8", // teal
  "var(--color-category-violet)", // violet (lighter in dark theme)
  "#eda100", // yellow
  "#e87ba4", // magenta
  // A month commonly has around fifteen categories: these keep the tail coloured.
  "#834dde", // purple
  "#905b21", // brown
  "#dc70f4", // orchid
  "#9ba032", // olive
  "#b135b1", // plum
  "#bfa1e5", // lavender
  "#765998", // grape
  "#59bbfb", // sky
  "#0f6f95", // petrol
  "#20cbba", // turquoise
] as const;

/** "Sem categoria": a neutral, not a hue — it is the absence of a category. */
export const uncategorizedColor = "#898781";

/**
 * What a generated colour must stay away from: the palette (with the violet of
 * both themes), the neutral, and the income/expense green and red of both themes.
 */
const reserved = [
  ...categoryPalette.filter((color) => color.startsWith("#")),
  uncategorizedColor,
  ...[tokens.colors.categoryViolet, tokens.colors.success, tokens.colors.error].flatMap(({ light, dark }) => [light, dark]),
].map(hexToOklab);

interface Candidate {
  hex: string;
  lab: Oklab;
  colorBlind: Oklab[];
}

const describe = (hex: string): Candidate => ({ hex, lab: hexToOklab(hex), colorBlind: colorBlindOklab(hex) });

/** Whether two colours can touch in the donut, for full-colour and red-green colour-blind readers. */
const canTouch = (one: Candidate, other: Candidate) =>
  oklabDistance(one.lab, other.lab) >= 15 &&
  one.colorBlind.every((lab, i) => oklabDistance(lab, other.colorBlind[i]) >= 8);

/** In-gamut colours outside the income/expense hues that can touch the neutral. */
function candidates(): Candidate[] {
  const neutral = describe(uncategorizedColor);
  const found: Candidate[] = [];
  for (const lightness of [0.52, 0.6, 0.68, 0.76]) {
    for (const chroma of [0.1, 0.14, 0.18]) {
      for (let hue = 0; hue < 360; hue += 6) {
        if ((hue >= 8 && hue < 36) || (hue > 118 && hue < 178)) continue;
        const angle = (hue * Math.PI) / 180;
        const hex = oklabToHex([lightness, chroma * Math.cos(angle), chroma * Math.sin(angle)]);
        if (!hex) continue;
        const candidate = describe(hex);
        if (candidate.colorBlind.every((lab, i) => oklabDistance(lab, neutral.colorBlind[i]) >= 8)) found.push(candidate);
      }
    }
  }
  return found;
}

let pool: Candidate[] | null = null;
const generated: Candidate[] = [];

/** The candidate least like every colour in use, among those that can touch the previous slice. */
function generateNext() {
  pool ??= candidates();
  const used = [...reserved, ...generated.map((color) => color.lab)];
  const previous = generated.at(-1) ?? describe(categoryPalette[categoryPalette.length - 1]);
  let best = pool[0];
  let bestDistance = -1;
  for (const candidate of pool) {
    if (!canTouch(candidate, previous)) continue;
    const distance = Math.min(...used.map((lab) => oklabDistance(candidate.lab, lab)));
    if (distance > bestDistance) [best, bestDistance] = [candidate, distance];
  }
  generated.push(best);
}

/** Colour of the nth category: the palette, then as many generated ones as needed. */
export function categoryColor(index: number): string {
  const fixed = categoryPalette[index];
  if (fixed) return fixed;
  const position = index - categoryPalette.length;
  while (generated.length <= position) generateNext();
  return generated[position].hex;
}
