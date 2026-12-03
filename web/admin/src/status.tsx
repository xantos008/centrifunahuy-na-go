import { useEffect, useRef, useState } from "react";
import { command, message } from "./api";
import type { Session } from "./api";
import { Field, Heading, Metric, Notice } from "./common";

type NodeInfo = {
  uid: string;
  name: string;
  version: string;
  num_clients: number;
  num_users: number;
  num_channels: number;
  num_subs: number;
  metrics?: { interval?: number; items?: Record<string, number> };
  process?: { cpu?: number; rss?: number | string };
};

const number = Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });
const bytesPerMiB = 1024 ** 2;
const refreshDelay = 4_000;
const rateNames = [
  "Protocol messages received",
  "Protocol messages sent",
  "Connections accepted",
  "Subscriptions accepted",
  "API commands",
  "Publications sent to broker",
];

function formatRSS(bytes: number | string | undefined) {
  const rss = Number(bytes);
  return Number.isInteger(rss) && rss >= 0
    ? `${number.format(rss / bytesPerMiB)} MiB`
    : "Unavailable";
}

function aggregate(nodes: NodeInfo[]) {
  const clients = new Map<string, number>();
  const rates = Array<number>(rateNames.length).fill(0);
  let coverage = 0;
  for (const node of nodes) {
    const interval = node.metrics?.interval;
    const items = Object.entries(node.metrics?.items ?? {});
    if (!interval || items.length === 0) continue;
    coverage++;
    const apiCounts = items.some(([key]) =>
      key.includes(".api.command_duration_seconds_histogram.count."),
    )
      ? ".api.command_duration_seconds_histogram.count."
      : ".api.command_duration_seconds.count.";
    for (const [key, count] of items) {
      if (key.includes(".client.connections_inflight.")) {
        const name =
          key.match(
            /\.client_name\.(.+?)(?=\.client_version\.|\.transport\.|$)/,
          )?.[1] ?? "Unspecified";
        clients.set(name, (clients.get(name) ?? 0) + count);
      }
      if (key.includes(".transport.messages_received."))
        rates[0] += count / interval;
      if (key.includes(".transport.messages_sent."))
        rates[1] += count / interval;
      if (key.includes(".client.connections_accepted."))
        rates[2] += count / interval;
      if (key.includes(".client.subscriptions_accepted."))
        rates[3] += count / interval;
      if (key.includes(apiCounts)) rates[4] += count / interval;
      if (
        key.includes(".node.messages_sent_count.") &&
        key.endsWith(".type.publication")
      )
        rates[5] += count / interval;
    }
  }
  return {
    coverage,
    rates,
    clients: [...clients.entries()]
      .filter(([, count]) => count > 0)
      .sort((a, b) => b[1] - a[1]),
  };
}

export function Status({ session }: { session: Session }) {
  const [nodes, setNodes] = useState<NodeInfo[]>();
  const [error, setError] = useState("");
  const [pending, setPending] = useState(true);
  const [selectedNode, setSelectedNode] = useState("");
  const refresh = useRef<(() => Promise<void>) | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number | undefined;
    let inFlight = false;

    async function load() {
      if (inFlight || signal.aborted) return;
      window.clearTimeout(timer);
      inFlight = true;
      setPending(true);
      try {
        const result = await command<{ nodes: NodeInfo[] }>(
          session,
          "info",
          undefined,
          signal,
        );
        if (!signal.aborted) {
          setNodes(result?.nodes ?? []);
          setError("");
        }
      } catch (error) {
        if (!signal.aborted) setError(message(error));
      } finally {
        inFlight = false;
        if (!signal.aborted) {
          setPending(false);
          timer = window.setTimeout(load, refreshDelay);
        }
      }
    }

    refresh.current = load;
    void load();
    return () => {
      window.clearTimeout(timer);
      controller.abort();
      refresh.current = null;
    };
  }, [session]);
  const total = (
    key: "num_clients" | "num_users" | "num_channels" | "num_subs",
  ) =>
    number.format(nodes?.reduce((sum, node) => sum + (node[key] ?? 0), 0) ?? 0);
  const currentNode = nodes?.find((node) => node.uid === selectedNode);
  const metricNodes = currentNode ? [currentNode] : (nodes ?? []);
  const metrics = aggregate(metricNodes);
  return (
    <>
      <Heading title="Cluster status">
        <button disabled={pending} onClick={() => void refresh.current?.()}>
          Refresh
        </button>
      </Heading>
      {error && <Notice error>{error}</Notice>}
      {pending && !nodes && <Notice>Loading cluster status…</Notice>}
      {nodes && (
        <>
          <dl className="metrics">
            <Metric title="Nodes">{nodes.length}</Metric>
            <Metric title="Connections">{total("num_clients")}</Metric>
            <Metric title="Users across nodes">{total("num_users")}</Metric>
            <Metric title="Subscriptions">{total("num_subs")}</Metric>
          </dl>
          <section className="panel">
            <h2>Nodes</h2>
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Node</th>
                    <th scope="col">Version</th>
                    <th scope="col">Connections</th>
                    <th scope="col">Users</th>
                    <th scope="col">Channels</th>
                    <th scope="col">CPU</th>
                    <th scope="col">RSS</th>
                  </tr>
                </thead>
                <tbody>
                  {nodes.map((node) => (
                    <tr key={node.uid}>
                      <th scope="row">{node.name || node.uid}</th>
                      <td>{node.version}</td>
                      <td>{number.format(node.num_clients ?? 0)}</td>
                      <td>{number.format(node.num_users ?? 0)}</td>
                      <td>{number.format(node.num_channels ?? 0)}</td>
                      <td>
                        {node.process
                          ? `${number.format(node.process.cpu ?? 0)}%`
                          : "Unavailable"}
                      </td>
                      <td>{formatRSS(node.process?.rss)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {nodes.length === 0 && <p>No cluster nodes were reported.</p>}
          </section>
          {nodes.length > 1 && (
            <div className="panel controls">
              <Field title="Metrics scope">
                <select
                  name="node"
                  value={currentNode?.uid ?? ""}
                  onChange={(event) => setSelectedNode(event.target.value)}
                >
                  <option value="">All nodes</option>
                  {nodes.map((node) => (
                    <option key={node.uid} value={node.uid}>
                      {node.name || node.uid}
                    </option>
                  ))}
                </select>
              </Field>
            </div>
          )}
          <div className="columns">
            <section className="panel">
              <h2>Traffic rates</h2>
              {metrics.coverage > 0 ? (
                <>
                  <p className="muted">
                    Latest reported intervals from {metrics.coverage} of{" "}
                    {metricNodes.length} nodes, per second.
                  </p>
                  <dl className="pairs">
                    {rateNames.map((name, index) => (
                      <div key={name}>
                        <dt>{name}</dt>
                        <dd>{number.format(metrics.rates[index])}</dd>
                      </div>
                    ))}
                  </dl>
                </>
              ) : (
                <p className="muted">
                  No node metric intervals have been reported.
                </p>
              )}
            </section>
            <section className="panel">
              <h2>Active connections by client</h2>
              {metrics.clients.length > 0 ? (
                <dl className="pairs">
                  {metrics.clients.map(([name, count]) => (
                    <div key={name}>
                      <dt>{name}</dt>
                      <dd>{number.format(count)}</dd>
                    </div>
                  ))}
                </dl>
              ) : (
                <p className="muted">No active client names were reported.</p>
              )}
            </section>
          </div>
        </>
      )}
    </>
  );
}
