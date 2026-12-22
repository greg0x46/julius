import { describe, expect, it } from "vitest";
import { portfolioRatio, multiplyDecimals, subtractDecimals, sumDecimals } from "./decimal";
describe("investment decimal amounts", () => {
 it("funds fractional purchases exactly, including acquisition costs", () => {
  expect(sumDecimals([multiplyDecimals("3", "0.331"), "0.001", "0.002"])).toBe("0.996");
 });
 it("preserves amounts beyond Number's integer precision", () => {
  expect(subtractDecimals("9007199254740993.01", "9007199254740993.00")).toBe("0.01");
  expect(multiplyDecimals("9007199254740993", "2")).toBe("18014398509481986.00");
 });
});

it("keeps the allocation denominator exact and rejects nonpositive bases", () => {
 expect(portfolioRatio("123","0")).toBeNull();
 expect(portfolioRatio("123","-1")).toBeNull();
 expect(portfolioRatio("9007199254740993.01","18014398509481986.02")).toBe("0.5000000000");
 expect(portfolioRatio("-2","3")).toBe("-0.6666666667");
});
