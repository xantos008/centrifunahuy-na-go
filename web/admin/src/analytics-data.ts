export type AnalyticsView =
  "trends" | "leaderboard" | "user" | "channel" | "connection" | "recorder";
export type AnalyticsCapabilities = {
  exports: string[];
  flight_recorder: boolean;
};
export type AnalyticsQuery = {
  from: string;
  to: string;
  metric?: string;
  user?: string;
  channel?: string;
  client?: string;
  namespace?: string;
  op?: string;
  label_key?: string;
  label_value?: string;
  order?: string;
  noise?: string;
  code?: number;
  limit?: number;
};

export type Point = { time: string; series: string; value: number };
export type Rank = {
  name: string;
  group?: string;
  total: number;
  peak: number;
  points?: number[];
};
export type AnalyticsEvent = {
  time: string;
  client?: string;
  user?: string;
  channel?: string;
  op: string;
  method?: string;
  namespace?: string;
  node?: string;
  error?: number;
  disconnect?: number;
  duration?: number;
};
export type Profile = {
  client: string;
  user?: string;
  name?: string;
  version?: string;
  transport?: string;
  node?: string;
  connected_at?: string;
  tail?: boolean;
  latency_p95?: number;
  labels?: Record<string, string>;
};

export type AnalyticsResult = {
  points?: Point[];
  ranks?: Rank[];
  events?: AnalyticsEvent[];
  profiles?: Profile[];
  summary?: Record<string, number>;
  bucket_seconds?: number;
  partial?: boolean;
  truncated?: boolean;
  namespace?: string;
};

export const analyticsEndpoint = "admin/x/v1/analytics/";
export const eventLimit = 200;

export const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const localTime = new Intl.DateTimeFormat(undefined, {
  dateStyle: "medium",
  timeStyle: "medium",
});

export function localDate(value: string) {
  return localTime.format(new Date(value));
}

export function asLocalInput(date: Date) {
  const local = new Date(date.getTime() - date.getTimezoneOffset() * 60_000);
  return local.toISOString().slice(0, 19);
}

const amount = new Intl.NumberFormat(undefined, { maximumFractionDigits: 3 });

export function formatValue(value: number, unit = "") {
  return (
    amount.format(unit === "ms" ? value / 1e6 : value) +
    (unit ? " " + unit : "")
  );
}

export function humanize(value: string) {
  const words = value.replaceAll("_", " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

const errorNames: Record<number, string> = {
  100: "Internal server error",
  101: "Unauthorized",
  102: "Unknown channel",
  103: "Permission denied",
  104: "Method not found",
  105: "Already subscribed",
  106: "Limit exceeded",
  107: "Bad request",
  108: "Not available",
  109: "Token expired",
  110: "Expired",
  111: "Too many requests",
  112: "Unrecoverable position",
  113: "Concurrent pagination",
};
const disconnectNames: Record<number, string> = {
  3000: "Connection closed",
  3001: "Shutdown",
  3004: "Internal server error",
  3005: "Connection expired",
  3006: "Subscription expired",
  3008: "Slow consumer",
  3009: "Write error",
  3010: "Insufficient state",
  3011: "Force reconnect",
  3012: "No pong",
  3013: "Too many requests",
  3014: "State invalidated",
  3500: "Invalid token",
  3501: "Bad request",
  3502: "Stale connection",
  3503: "Force disconnect",
  3504: "Connection limit",
  3505: "Channel limit",
  3506: "Inappropriate protocol",
  3507: "Permission denied",
  3508: "Not available",
  3509: "Too many errors",
};

export function describeCode(code: number, type: "error" | "disconnect") {
  const reason = (type === "error" ? errorNames : disconnectNames)[code];
  return reason ? `${reason} (${code})` : `${humanize(type)} code ${code}`;
}

export function eventReason(event: AnalyticsEvent) {
  return [
    event.error ? describeCode(event.error, "error") : "",
    event.disconnect ? describeCode(event.disconnect, "disconnect") : "",
  ]
    .filter(Boolean)
    .join(" / ");
}

export const leaderboards = [
  {
    key: "top_users_activity",
    source: "operations",
    title: "Top users by activity",
    target: "user",
  },
  {
    key: "top_users_publications",
    source: "publications",
    title: "Top users by publications",
    target: "user",
  },
  {
    key: "top_channels_subscribers",
    source: "subscriptions",
    title: "Top channels by subscribers",
    target: "channel",
  },
  {
    key: "top_channels_activity",
    source: "operations",
    title: "Top channels by activity",
    target: "channel",
  },
] as const;
