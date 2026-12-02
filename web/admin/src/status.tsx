import { useEffect, useState } from "react";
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
};

const number = Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });
const rateNames = [
  "Protocol messages received",
  "Protocol messages sent",
  "Connections accepted",
  "Subscriptions accepted",
  "API commands",
  "Publications sent to broker",
];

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
  const [refresh, setRefresh] = useState(0);
  const [pending, setPending] = useState(true);
  const [selectedNode, setSelectedNode] = useState("");
  useEffect(() => {
    let current = true;
    command<{ nodes: NodeInfo[] }>(session, "info")
      .then((result) => {
        if (current) setNodes(result?.nodes ?? []);
      })
      .catch((error) => {
        if (current) setError(message(error));
      })
      .finally(() => {
        if (current) setPending(false);
      });
    return () => {
      current = false;
    };
  }, [session, refresh]);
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
        <button
          disabled={pending}
          onClick={() => {
            setError("");
            setPending(true);
            setRefresh((value) => value + 1);
          }}
        >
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
                    <th>Node</th>
                    <th>Version</th>
                    <th>Connections</th>
                    <th>Users</th>
                    <th>Channels</th>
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
