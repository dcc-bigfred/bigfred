import { describe, expect, it } from "vitest";

import type { Handset } from "../api/remotes";
import {
  batteryLevel,
  codeWasUsed,
  formatAge,
  handsetLabel,
  isReportStale,
  pingState,
  replaceStation,
  signalLevel,
} from "./handsets";

function handset(over: Partial<Handset>): Handset {
  return {
    clientKey: "withrottle:x",
    commandStationId: 1,
    protocol: "withrottle",
    paired: true,
    online: true,
    idleBraked: false,
    lastSeenAt: 0,
    byCode: false,
    allowAllVehicles: true,
    allowedVehicles: [],
    ...over,
  };
}

describe("levels", () => {
  it("marks low battery and weak signal", () => {
    expect([19, 20, 40].map(batteryLevel)).toEqual(["poor", "fair", "good"]);
    expect([-76, -75, -67].map(signalLevel)).toEqual(["poor", "fair", "good"]);
  });
});

describe("pingState", () => {
  it("does not alarm about a device that never answers", () => {
    expect(pingState(handset({ ping: { at: 1 } }))).toEqual({ kind: "unknown" });
    expect(pingState(handset({}))).toEqual({ kind: "unknown" });
  });
  it("alarms when a device stopped answering", () => {
    expect(pingState(handset({ ping: { at: 2, lastReplyAt: 1 } }))).toEqual({ kind: "lost" });
  });
  it("does not alarm about a handset that is switched off", () => {
    expect(pingState(handset({ online: false, ping: { at: 2, lastReplyAt: 1 } }))).toEqual({ kind: "unknown" });
  });
  it("shows whole milliseconds, never 0", () => {
    expect(pingState(handset({ ping: { at: 1, rttUs: 4400 } }))).toEqual({ kind: "ok", ms: 4 });
    expect(pingState(handset({ ping: { at: 1, rttUs: 300 } }))).toEqual({ kind: "ok", ms: 1 });
  });
});

describe("handsetLabel", () => {
  const a = handset({ clientKey: "withrottle:a", uuid: "3f2b8c1e-5d4a-4f6b-9c7d-0a1b2c3d4e5f", name: "LongFred" });
  it("tells handsets of the same name apart", () => {
    const b = handset({ clientKey: "withrottle:b", uuid: "7c9e6679-7425-40de-944b-e07fc1f90ae7", name: "LongFred" });
    expect(handsetLabel(a, [a])).toBe("LongFred");
    expect(handsetLabel(a, [a, b])).toBe("LongFred (3f2b8c1e)");
  });
  it("falls back to what identifies the handset", () => {
    const z21 = handset({ clientKey: "z21:10.0.0.8:21105", protocol: "z21" });
    expect(handsetLabel(z21, [z21])).toBe("10.0.0.8:21105");
    expect(handsetLabel({ ...a, name: undefined }, [])).toBe("3f2b8c1e");
  });
});

describe("codeWasUsed", () => {
  const code = { createdAt: 100 };
  it("waits while the code is pending, whoever else pairs", () => {
    expect(codeWasUsed(code, code, [handset({ pairedAt: 150, byCode: true })])).toBe(false);
  });
  it("ignores handsets that registered themselves and older ones", () => {
    const others = [handset({ pairedAt: 150 }), handset({ pairedAt: 50, byCode: true })];
    expect(codeWasUsed(code, null, others)).toBe(false);
  });
  it("sees the handset the code paired", () => {
    expect(codeWasUsed(code, null, [handset({ pairedAt: 150, byCode: true })])).toBe(true);
  });
});

describe("lists", () => {
  it("replaces one station and keeps the others", () => {
    const one = handset({ clientKey: "withrottle:1", commandStationId: 1 });
    const two = handset({ clientKey: "withrottle:2", commandStationId: 2 });
    expect(replaceStation([one, two], 1, [])).toEqual([two]);
    expect(replaceStation([two], 1, [one])).toEqual([two, one]);
  });
  it("marks old reports", () => {
    expect(isReportStale({ reportedAt: 0 }, 180_001)).toBe(true);
    expect(isReportStale({ reportedAt: 0 }, 180_000)).toBe(false);
    expect(isReportStale({}, 1e12)).toBe(false);
  });
  it("formats ages", () => {
    expect(formatAge(0, 5_000, "en")).toBe("5 seconds ago");
    expect(formatAge(0, 120_000, "en")).toBe("2 minutes ago");
    expect(formatAge(9_000, 5_000, "en")).toBe("now");
  });
});
