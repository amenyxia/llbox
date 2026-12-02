import { timeAgo } from "./utils";

/** "2 hours ago" for a time in Unix milliseconds. */
export const agoText = (ms: number) => timeAgo(new Date(ms).toISOString());

/** The full date and time, for a tooltip. */
export const fullTime = (ms: number) => new Date(ms).toLocaleString();

/** "Offline since 2 hours ago", or just "Offline" when it was never seen. */
export const offlineSince = (lastSeen?: number) => (lastSeen ? `Offline since ${agoText(lastSeen)}` : "Offline");
