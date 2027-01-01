/** Lightness, green-red and blue-yellow axes of OKLab, where distance tracks perceived difference. */
export type Oklab = readonly [number, number, number];

const toLinear = (value: number) => (value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4);
const fromLinear = (value: number) => (value <= 0.0031308 ? value * 12.92 : 1.055 * value ** (1 / 2.4) - 0.055);

const hexToLinear = (hex: string) =>
  [1, 3, 5].map((start) => toLinear(parseInt(hex.slice(start, start + 2), 16) / 255));

function linearToOklab([r, g, b]: number[]): Oklab {
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  return [
    0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
    1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s,
    0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s,
  ];
}

export const hexToOklab = (hex: string): Oklab => linearToOklab(hexToLinear(hex));

// Machado et al. (2009), full severity, on linear RGB.
const redGreenBlindness = [
  [[0.152286, 1.052583, -0.204868], [0.114503, 0.786281, 0.099216], [-0.003882, -0.048116, 1.051998]],
  [[0.367322, 0.860646, -0.227968], [0.280085, 0.672501, 0.047413], [-0.01182, 0.04294, 0.968881]],
];

/** The colour as seen with protanopia and with deuteranopia. */
export function colorBlindOklab(hex: string): Oklab[] {
  const rgb = hexToLinear(hex);
  return redGreenBlindness.map((matrix) =>
    linearToOklab(
      matrix.map((row) => Math.min(1, Math.max(0, row.reduce((sum, weight, i) => sum + weight * rgb[i], 0)))),
    ),
  );
}

/** Null when sRGB cannot show the colour. */
export function oklabToHex([lightness, a, b]: Oklab): string | null {
  const l = (lightness + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (lightness - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (lightness - 0.0894841775 * a - 1.291485548 * b) ** 3;
  const channels = [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];
  if (channels.some((value) => value < 0 || value > 1)) return null;
  return `#${channels.map((value) => Math.round(fromLinear(value) * 255).toString(16).padStart(2, "0")).join("")}`;
}

/** Perceived difference x100: about 2 is practically the same colour. */
export function oklabDistance(one: Oklab, other: Oklab): number {
  return 100 * Math.hypot(one[0] - other[0], one[1] - other[1], one[2] - other[2]);
}
