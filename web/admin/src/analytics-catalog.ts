type Export =
  | "operations"
  | "connections"
  | "subscriptions"
  | "publications"
  | "notifications";
type Filters =
  "user" | "channel" | "client" | "namespace" | "op" | "code" | "label";
type Metric = {
  key: string;
  title: string;
  source: Export;
  kind?: "area" | "bar";
  unit?: string;
  filters?: Filters[];
};

const operationFilters: Filters[] = [
  "user",
  "channel",
  "client",
  "namespace",
  "op",
  "label",
  "code",
];
const connectionFilters: Filters[] = ["user", "client", "label"];
const subscriptionFilters: Filters[] = [
  "user",
  "channel",
  "client",
  "namespace",
];
const publicationFilters: Filters[] = [
  "user",
  "channel",
  "client",
  "namespace",
];
const operations = (
  key: string,
  title: string,
  options: Partial<Metric> = {},
): Metric => ({
  key,
  title,
  source: "operations",
  filters: operationFilters,
  ...options,
});
const connections = (
  key: string,
  title: string,
  options: Partial<Metric> = {},
): Metric => ({
  key,
  title,
  source: "connections",
  filters: connectionFilters,
  ...options,
});
const subscriptions = (
  key: string,
  title: string,
  options: Partial<Metric> = {},
): Metric => ({
  key,
  title,
  source: "subscriptions",
  filters: subscriptionFilters,
  ...options,
});
const publications = (
  key: string,
  title: string,
  options: Partial<Metric> = {},
): Metric => ({
  key,
  title,
  source: "publications",
  filters: publicationFilters,
  ...options,
});

export const trendGroups: { title: string; metrics: Metric[] }[] = [
  {
    title: "Operations",
    metrics: [
      operations("operations", "Operations rate", { unit: "/s" }),
      operations("operations_by_type", "Operations by type", {
        kind: "area",
        unit: "/s",
      }),
      operations("operations_by_namespace", "Operations by namespace", {
        kind: "area",
        unit: "/s",
      }),
      operations("rpc_by_method", "RPC calls by method", { kind: "area" }),
    ],
  },
  {
    title: "Errors and health",
    metrics: [
      operations("errors_by_code", "Errors by code", { kind: "bar" }),
      operations("errors_by_op", "Errors by operation", { kind: "bar" }),
      operations("disconnects_by_code", "Disconnect rate by code", {
        kind: "bar",
        unit: "/s",
      }),
    ],
  },
  {
    title: "Latency",
    metrics: [
      operations("latency_p50", "Operation latency p50", { unit: "ms" }),
      operations("latency_p95", "Operation latency p95", { unit: "ms" }),
      operations("latency_p99", "Operation latency p99", { unit: "ms" }),
      operations("latency_by_op", "Operation latency p95 by type", {
        unit: "ms",
      }),
      operations("latency_by_namespace", "Operation latency p95 by namespace", {
        unit: "ms",
      }),
      connections("connection_latency", "Connection latency p95", {
        unit: "ms",
      }),
    ],
  },
  {
    title: "Connections",
    metrics: [
      connections("active_connections", "Active connections"),
      operations("lifecycle", "Connect and disconnect rate", {
        kind: "area",
        unit: "/s",
      }),
      connections("transport", "Connections by transport", { kind: "area" }),
      connections("sdk", "Connections by SDK version", { kind: "area" }),
      connections("nodes", "Connections by node", { kind: "area" }),
      connections("connections_by_label", "Connections by label", {
        kind: "area",
      }),
    ],
  },
  {
    title: "Users",
    metrics: [
      connections("active_users", "Active users"),
      connections("users_by_label", "Active users by label", { kind: "area" }),
      connections("connections_per_user", "Connections per user"),
    ],
  },
  {
    title: "Subscriptions",
    metrics: [
      subscriptions("active_subscriptions", "Active subscriptions"),
      subscriptions("active_channels", "Active channels"),
      subscriptions(
        "subscriptions_by_namespace",
        "Subscriptions by namespace",
        { kind: "area" },
      ),
      subscriptions("subscriptions_per_client", "Subscriptions per client"),
      operations("subscription_changes", "Subscribe and unsubscribe rate", {
        kind: "area",
        unit: "/s",
      }),
    ],
  },
  {
    title: "Messaging",
    metrics: [
      publications("publications_by_source", "Publications by source", {
        kind: "area",
      }),
      publications("publications_by_namespace", "Publications by namespace", {
        kind: "area",
      }),
      publications("bytes", "Publication throughput", { unit: "B/s" }),
      publications(
        "bytes_by_namespace",
        "Publication throughput by namespace",
        { kind: "area", unit: "B/s" },
      ),
      publications("delivered", "Delivered messages", {
        filters: ["channel", "namespace"],
      }),
    ],
  },
  {
    title: "Push notifications",
    metrics: [
      {
        key: "push_by_platform",
        title: "Push volume by platform",
        source: "notifications",
        kind: "area",
        filters: ["user"],
      },
      {
        key: "push_funnel",
        title: "Push delivery funnel",
        source: "notifications",
        kind: "bar",
        filters: ["user"],
      },
      {
        key: "push_errors",
        title: "Push errors by code",
        source: "notifications",
        kind: "bar",
        filters: ["user"],
      },
    ],
  },
];

export const trendMetrics = trendGroups.flatMap((group) => group.metrics);
