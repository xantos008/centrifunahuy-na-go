import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { command, message, read, RequestError } from "./api";
import type { Session, Target } from "./api";
import { Field, Heading, JSONView, Metric, Notice } from "./common";

type Connection = { node: string; key: string; transport?: string };
type Coverage = {
  nodes_known?: string[];
  nodes_responded?: string[];
  truncated?: boolean;
};
type Inspection = Target & {
  partial: boolean;
  errors?: string[];
  user?: {
    connections?: Coverage & { rows?: Connection[] };
    status?: { active: number; online: number };
    block?: { blocked?: boolean; storage: string };
    invalidate_tokens_storage?: string;
    revoke_token_storage?: string;
  };
  channel?: {
    namespace: string;
    pattern?: string;
    options?: { fields: unknown[] };
    presence?: { num_clients: number; num_users: number };
    history?: { offset: number; epoch: string };
    map?: { num_keys: number };
  };
};

export function TargetFields({
  value,
  onChange,
  disabled,
}: {
  value: Target;
  onChange: (value: Target) => void;
  disabled?: boolean;
}) {
  return (
    <>
      <Field title="Entity type">
        <select
          name="type"
          value={value.type}
          disabled={disabled}
          onChange={(event) =>
            onChange({
              ...value,
              type: event.target.value === "channel" ? "channel" : "user",
            })
          }
        >
          <option value="user">User</option>
          <option value="channel">Channel</option>
        </select>
      </Field>
      <Field title={value.type === "channel" ? "Channel name" : "User ID"}>
        <input
          name="entity"
          autoComplete="off"
          spellCheck={false}
          value={value.entity}
          disabled={disabled}
          required
          onChange={(event) =>
            onChange({ ...value, entity: event.target.value })
          }
        />
      </Field>
    </>
  );
}

type Action = {
  method: string;
  label: string;
  client?: string;
  node?: string;
  reconnect?: boolean;
};

function storageLabel(storage: string) {
  if (storage === "database") return "Durable (PostgreSQL)";
  if (storage === "redis") return "Redis-backed";
  return "In memory";
}

function ConfirmAction({
  action,
  entity,
  apply,
  cancel,
}: {
  action: Action;
  entity: string;
  apply: () => void;
  cancel: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    return () => element?.close();
  }, []);

  return (
    <dialog ref={dialog} onCancel={cancel} aria-labelledby="confirm-title">
      <h2 id="confirm-title">{action.label}</h2>
      <p>
        Apply this action to{" "}
        <strong translate="no">{action.client ?? entity}</strong>?
      </p>
      {action.method === "invalidate_user_tokens" && (
        <p>Connection tokens issued before now will be rejected.</p>
      )}
      {action.method === "revoke_token" && (
        <p>Revoking this token affects every connection that uses it.</p>
      )}
      <div className="actions">
        <button onClick={cancel} autoFocus>
          Cancel
        </button>
        <button className="danger" onClick={apply}>
          Confirm {action.label.toLowerCase()}
        </button>
      </div>
    </dialog>
  );
}

function timestamp(seconds: number) {
  return seconds > 0
    ? new Date(seconds * 1000).toLocaleString()
    : "Unavailable";
}

export function Inspect({
  session,
  openTrace,
}: {
  session: Session;
  openTrace: (target: Target) => void;
}) {
  const [target, setTarget] = useState<Target>({ type: "user", entity: "" });
  const [data, setData] = useState<Inspection>();
  const [confirmation, setConfirmation] = useState<Action>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [feedback, setFeedback] = useState("");

  async function load(value: Target) {
    const query = new URLSearchParams(value);
    const result = await read<Inspection>(
      `admin/x/v1/inspect?${query}`,
      session,
    );
    setData(result);
  }

  async function inspect(event: FormEvent) {
    event.preventDefault();
    setData(undefined);
    setConfirmation(undefined);
    setBusy(true);
    setError("");
    setFeedback("");
    try {
      await load(target);
    } catch (error) {
      setError(message(error));
    } finally {
      setBusy(false);
    }
  }

  async function apply() {
    if (!confirmation || !data) return;
    setBusy(true);
    setError("");
    setFeedback("");
    setConfirmation(undefined);
    try {
      if (
        confirmation.method === "revoke_token" &&
        confirmation.client &&
        confirmation.node
      ) {
        const query = new URLSearchParams({
          user: data.entity,
          client: confirmation.client,
          node: confirmation.node,
        });
        const { uid } = await read<{ uid: string }>(
          `admin/x/v1/inspect/connection-token?${query}`,
          session,
        ).catch((error: unknown) => {
          if (error instanceof RequestError && error.status === 404) {
            throw new Error(
              "This connection has no revocable token. Inspect the user again to refresh the connection list.",
            );
          }
          throw error;
        });
        await command(session, "revoke_token", { uid });
      } else {
        await command(session, confirmation.method, {
          [data.type]: data.entity,
          client: confirmation.client,
          disconnect: confirmation.reconnect
            ? { code: 3011, reason: "force reconnect" }
            : undefined,
        });
      }
      setFeedback(`${confirmation.label} completed.`);
      await load({ type: data.type, entity: data.entity });
    } catch (error) {
      setError(message(error));
    } finally {
      setBusy(false);
    }
  }

  const user = data?.user;
  const channel = data?.channel;
  const actions: Action[] = [];
  if (user) {
    actions.push({ method: "disconnect", label: "Disconnect user" });
    if (user.invalidate_tokens_storage)
      actions.push({
        method: "invalidate_user_tokens",
        label: "Invalidate connection tokens",
      });
    if (user.block?.blocked !== undefined)
      actions.push(
        user.block.blocked
          ? { method: "unblock_user", label: "Unblock user" }
          : { method: "block_user", label: "Block user" },
      );
  }
  if (channel?.history)
    actions.push({ method: "history_remove", label: "Clear history" });
  if (channel?.map) actions.push({ method: "map_clear", label: "Clear map" });
  return (
    <>
      <Heading title="Inspector" />
      <form className="panel controls" onSubmit={inspect}>
        <TargetFields value={target} onChange={setTarget} disabled={busy} />
        <button className="primary" disabled={busy}>
          Inspect
        </button>
      </form>
      {error && <Notice error>{error}</Notice>}
      {feedback && <Notice>{feedback}</Notice>}
      {busy && <Notice>Working…</Notice>}
      {data && (
        <>
          <section className="panel">
            <h2>
              {data.type === "user" ? "User" : "Channel"}{" "}
              <span className="mono" translate="no">
                {data.entity}
              </span>
            </h2>
            {data.partial && (
              <Notice>
                Partial results. Some data could not be collected
                {data.errors?.length ? ` (${data.errors.join(", ")})` : ""}.
              </Notice>
            )}
            <dl className="metrics">
              {user?.status && (
                <>
                  <Metric title="Last seen online">
                    {timestamp(user.status.online)}
                  </Metric>
                  <Metric title="Last active">
                    {timestamp(user.status.active)}
                  </Metric>
                </>
              )}
              {user?.block && (
                <Metric title="Block state">
                  {user.block.blocked === undefined
                    ? "Unknown"
                    : user.block.blocked
                      ? "Blocked"
                      : "Clear"}
                  <span className="badge storage">
                    {storageLabel(user.block.storage)}
                  </span>
                </Metric>
              )}
              {user?.invalidate_tokens_storage && (
                <Metric title="Connection token cutoff storage">
                  <span className="badge">
                    {storageLabel(user.invalidate_tokens_storage)}
                  </span>
                </Metric>
              )}
              {user?.revoke_token_storage && (
                <Metric title="Token revocation storage">
                  <span className="badge">
                    {storageLabel(user.revoke_token_storage)}
                  </span>
                </Metric>
              )}
              {channel && (
                <>
                  <Metric title="Namespace">
                    {channel.namespace || "Default"}
                  </Metric>
                  {channel.pattern && (
                    <Metric title="Pattern">{channel.pattern}</Metric>
                  )}
                </>
              )}
              {channel?.presence && (
                <>
                  <Metric title="Present connections">
                    {channel.presence.num_clients ?? 0}
                  </Metric>
                  <Metric title="Present users">
                    {channel.presence.num_users ?? 0}
                  </Metric>
                </>
              )}
              {channel?.history && (
                <Metric title="History offset">
                  {channel.history.offset ?? 0}
                </Metric>
              )}
              {channel?.map && (
                <Metric title="Map keys">{channel.map.num_keys ?? 0}</Metric>
              )}
            </dl>
            {channel?.options && (
              <details>
                <summary>Resolved channel options</summary>
                <JSONView data={channel.options.fields} />
              </details>
            )}
            {session.role === "admin" && (
              <div className="actions">
                <button onClick={() => openTrace(data)}>
                  Trace {data.type}
                </button>
                {actions.map((action) => (
                  <button
                    key={action.method}
                    disabled={busy}
                    onClick={() => setConfirmation(action)}
                  >
                    {action.label}
                  </button>
                ))}
              </div>
            )}
            {confirmation && (
              <ConfirmAction
                action={confirmation}
                entity={data.entity}
                apply={apply}
                cancel={() => setConfirmation(undefined)}
              />
            )}
          </section>
          {user?.connections && (
            <section className="panel">
              <h2>Connections</h2>
              <p className="muted">
                {user.connections.nodes_responded?.length ?? 0} of{" "}
                {user.connections.nodes_known?.length ?? 0} nodes responded
                {user.connections.truncated
                  ? ". The server limited this list"
                  : ""}
                .
              </p>
              {user.connections.rows?.length ? (
                <div className="table-scroll">
                  <table>
                    <thead>
                      <tr>
                        <th>Client</th>
                        <th>Node</th>
                        <th>Transport</th>
                        {session.role === "admin" && <th>Actions</th>}
                      </tr>
                    </thead>
                    <tbody>
                      {user.connections.rows.map((row) => (
                        <tr key={`${row.node}/${row.key}`}>
                          <th scope="row">{row.key}</th>
                          <td>{row.node}</td>
                          <td>{row.transport || "—"}</td>
                          {session.role === "admin" && (
                            <td>
                              <div className="actions">
                                <button
                                  disabled={busy}
                                  aria-label={`Disconnect client ${row.key}`}
                                  onClick={() =>
                                    setConfirmation({
                                      method: "disconnect",
                                      label: "Disconnect client",
                                      client: row.key,
                                    })
                                  }
                                >
                                  Disconnect
                                </button>
                                <button
                                  disabled={busy}
                                  aria-label={`Reconnect client ${row.key}`}
                                  onClick={() =>
                                    setConfirmation({
                                      method: "disconnect",
                                      label: "Reconnect client",
                                      client: row.key,
                                      reconnect: true,
                                    })
                                  }
                                >
                                  Reconnect
                                </button>
                                {user.revoke_token_storage && (
                                  <button
                                    disabled={busy}
                                    aria-label={`Revoke token for client ${row.key}`}
                                    onClick={() =>
                                      setConfirmation({
                                        method: "revoke_token",
                                        label: "Revoke token",
                                        client: row.key,
                                        node: row.node,
                                      })
                                    }
                                  >
                                    Revoke token
                                  </button>
                                )}
                              </div>
                            </td>
                          )}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                <p>No connections found.</p>
              )}
            </section>
          )}
        </>
      )}
    </>
  );
}
