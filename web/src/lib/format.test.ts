import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { busyRate, money, speedSource, type Estimate } from "./costs";
import { agoText, offlineSince } from "./since";
import { formatBytes, formatDuration, formatNumber, timeAgo } from "./utils";

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-06-01T12:00:00Z"));
});
afterEach(() => vi.useRealTimers());

describe("formatBytes", () => {
  it("scales units", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1536)).toBe("1.5 KiB");
    expect(formatBytes(5 * 1024 ** 3)).toBe("5.0 GiB");
    expect(formatBytes(200 * 1024 ** 2)).toBe("200 MiB");
    expect(formatBytes(2 * 1024 ** 5)).toBe("2048 TiB");
  });
  it("shows a dash for missing or non-finite values", () => {
    expect(formatBytes(null)).toBe("—");
    expect(formatBytes(undefined)).toBe("—");
    expect(formatBytes(NaN)).toBe("—");
  });
  it("keeps the sign", () => expect(formatBytes(-2048)).toBe("-2.0 KiB"));
});

describe("formatNumber / formatDuration", () => {
  it("formats numbers", () => {
    expect(formatNumber(1.2345)).toBe("1.23");
    expect(formatNumber(null)).toBe("—");
  });
  it("formats durations", () => {
    expect(formatDuration(850)).toBe("850 ms");
    expect(formatDuration(4200)).toBe("4.2 s");
    expect(formatDuration(30_000)).toBe("30 s");
    expect(formatDuration(3 * 60_000)).toBe("3 min");
    expect(formatDuration((2 * 60 + 5) * 60_000)).toBe("2 h 5 min");
    expect(formatDuration(undefined)).toBe("—");
  });
});

describe("timeAgo / since", () => {
  const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
  it("handles missing and invalid times", () => {
    expect(timeAgo(null)).toBe("never");
    expect(timeAgo("garbage")).toBe("never");
    expect(timeAgo("1970-01-01T00:00:00Z")).toBe("never");
  });
  it("is relative for recent times", () => {
    expect(timeAgo(ago(10_000))).toBe("just now");
    expect(timeAgo(ago(5 * 60_000))).toBe("5 minutes ago");
    expect(timeAgo(ago(2 * 3600_000))).toBe("2 hours ago");
    expect(timeAgo(ago(3 * 86400_000))).toBe("3 days ago");
  });
  it("agoText takes Unix milliseconds", () => {
    expect(agoText(Date.now() - 2 * 3600_000)).toBe("2 hours ago");
  });
  it("offlineSince says so, or just Offline when never seen", () => {
    expect(offlineSince(Date.now() - 2 * 3600_000)).toBe("Offline since 2 hours ago");
    expect(offlineSince(undefined)).toBe("Offline");
    expect(offlineSince(0)).toBe("Offline");
  });
});

describe("costs", () => {
  it("money picks digits by size and places the currency", () => {
    expect(money(0, "USD")).toBe("0.00 USD");
    expect(money(12.5, "$")).toBe("$12.50");
    expect(money(0.5, "€")).toBe("€0.50");
    expect(money(0.0042, "USD")).toBe("0.0042 USD");
    expect(money(0.1234, "$")).toBe("$0.123");
  });
  it("busyRate: rent is the hourly price, own is electricity", () => {
    expect(busyRate(undefined)).toBe(0);
    expect(busyRate({ kind: "rent", per_hour: 1.2 })).toBe(1.2);
    expect(busyRate({ kind: "rent" })).toBe(0);
    expect(busyRate({ kind: "own", watts_busy: 400, kwh_price: 0.25 })).toBeCloseTo(0.1);
    expect(busyRate({ kind: "own", watts_busy: 400 })).toBe(0);
  });
  it("speedSource says where a speed came from", () => {
    const base: Estimate = { model: "m", computer: "c", computer_name: "C", per_hour: 1 };
    expect(speedSource({ ...base, tg_source: "measured", tg_requests: 12 })).toBe("averaged over 12 recent requests");
    expect(speedSource({ ...base, pp_source: "measured", pp_requests: 3 })).toBe("averaged over 3 recent requests");
    expect(speedSource({ ...base, tg_source: "benchmark", benchmark_at: Date.UTC(2026, 0, 15, 12) })).toMatch(/^from a benchmark on /);
    expect(speedSource(base)).toBe("");
  });
});
