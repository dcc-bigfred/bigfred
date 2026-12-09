import type { Handset, RemotePendingPairing } from "../api/remotes";

export type Level = "good" | "fair" | "poor";

/** Above this the battery or signal of a report is shown as out of date. */
export const REPORT_STALE_MS = 3 * 60 * 1000;

const BATTERY_LOW_PERCENT = 20;
const BATTERY_FAIR_PERCENT = 40;
const SIGNAL_POOR_DBM = -75;
const SIGNAL_FAIR_DBM = -67;

export function batteryLevel(percent: number): Level {
  if (percent < BATTERY_LOW_PERCENT) return "poor";
  return percent < BATTERY_FAIR_PERCENT ? "fair" : "good";
}

export function signalLevel(dbm: number): Level {
  if (dbm < SIGNAL_POOR_DBM) return "poor";
  return dbm < SIGNAL_FAIR_DBM ? "fair" : "good";
}

export type PingState =
  | { kind: "unknown" }
  | { kind: "lost" }
  | { kind: "ok"; ms: number };

/** A device that has never answered is unknown, not lost: many phones do not. */
export function pingState(h: Pick<Handset, "ping" | "online">): PingState {
  if (!h.online || !h.ping) return { kind: "unknown" };
  if (h.ping.rttUs) {
    return { kind: "ok", ms: Math.max(1, Math.round(h.ping.rttUs / 1000)) };
  }
  return h.ping.lastReplyAt ? { kind: "lost" } : { kind: "unknown" };
}

export function isReportStale(h: Pick<Handset, "reportedAt">, now: number): boolean {
  return h.reportedAt != null && now - h.reportedAt > REPORT_STALE_MS;
}

/** The part of the client key after the protocol. */
export function clientEndpoint(clientKey: string): string {
  return clientKey.slice(clientKey.indexOf(":") + 1);
}

/**
 * Name to show for a handset. Handsets leave the factory with the same name, so
 * the start of the UUID is added when another one in the list is called the same.
 */
export function handsetLabel(h: Handset, all: readonly Handset[]): string {
  const name = h.name || h.hostname;
  if (!name) return h.uuid ? h.uuid.slice(0, 8) : clientEndpoint(h.clientKey);
  const shared = all.some(
    (o) => o.clientKey !== h.clientKey && (o.name || o.hostname) === name,
  );
  if (!shared) return name;
  return `${name} (${h.uuid ? h.uuid.slice(0, 8) : clientEndpoint(h.clientKey)})`;
}

/** Replaces the handsets of one command station in the list of a layout. */
export function replaceStation(
  all: readonly Handset[],
  commandStationId: number,
  handsets: readonly Handset[],
): Handset[] {
  return [
    ...all.filter((h) => h.commandStationId !== commandStationId),
    ...handsets,
  ];
}

/**
 * Whether the code the page shows has paired a handset: the code is used up and a
 * handset was paired by a code since it was made. Both times come from the server.
 */
export function codeWasUsed(
  code: Pick<RemotePendingPairing, "createdAt">,
  pending: Pick<RemotePendingPairing, "createdAt"> | null | undefined,
  handsets: readonly Handset[],
): boolean {
  if (pending?.createdAt === code.createdAt) return false;
  return handsets.some((h) => h.byCode && (h.pairedAt ?? 0) >= code.createdAt);
}

/** "5 minutes ago" in the language of the UI. */
export function formatAge(ms: number, now: number, locale: string): string {
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
  const seconds = Math.max(0, Math.round((now - ms) / 1000));
  if (seconds < 60) return rtf.format(-seconds, "second");
  if (seconds < 3600) return rtf.format(-Math.round(seconds / 60), "minute");
  if (seconds < 86400) return rtf.format(-Math.round(seconds / 3600), "hour");
  return rtf.format(-Math.round(seconds / 86400), "day");
}
