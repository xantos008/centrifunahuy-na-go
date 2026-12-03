import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { createRoot } from "react-dom/client";
import {
  message,
  passwordSession,
  read,
  request,
  restoreSession,
  startOIDC,
} from "./api";
import type { Init, Session, Target } from "./api";
import { Analytics } from "./analytics";
import { Audit } from "./audit";
import { Field, Notice } from "./common";
import { Inspect } from "./inspect";
import { Settings, Snapshots } from "./settings";
import { Status } from "./status";
import { Trace } from "./trace";
import "./style.css";

type View =
  | "status"
  | "inspect"
  | "trace"
  | "analytics"
  | "config"
  | "snapshots"
  | "audit";
const views: Array<{ key: View; title: string; admin?: true }> = [
  { key: "status", title: "Status" },
  { key: "inspect", title: "Inspector" },
  { key: "trace", title: "Live trace", admin: true },
  { key: "analytics", title: "Analytics" },
  { key: "config", title: "Configuration" },
  { key: "snapshots", title: "Snapshots" },
  { key: "audit", title: "Audit log", admin: true },
];

function viewFromLocation(): View {
  return (
    views.find((item) => location.hash === `#${item.key}`)?.key ?? "status"
  );
}

function Brand() {
  return (
    <div className="brand" translate="no">
      <span className="brand-mark" aria-hidden="true">
        <i />
        <i />
        <i />
      </span>
      Cedrazeka
    </div>
  );
}

function App() {
  const [settings, setSettings] = useState<Init>();
  const [session, setSession] = useState<Session>();
  const [error, setError] = useState("");
  const [pending, setPending] = useState(true);
  const [reload, setReload] = useState(0);
  const [signingOut, setSigningOut] = useState(false);
  const [view, setView] = useState(viewFromLocation);
  const [traceTarget, setTraceTarget] = useState<Target>();
  const main = useRef<HTMLElement>(null);

  useEffect(() => {
    const controller = new AbortController();
    async function init() {
      try {
        const config = await read<Init>("admin/init", undefined, {
          signal: controller.signal,
        });
        setSettings(config);
        if (!controller.signal.aborted)
          setSession(await restoreSession(config));
      } catch (error) {
        if (!controller.signal.aborted) setError(message(error));
      } finally {
        if (!controller.signal.aborted) setPending(false);
      }
    }
    void init();
    return () => controller.abort();
  }, [reload]);

  useEffect(() => {
    function navigate() {
      if (location.hash === "#main") return;
      setView(viewFromLocation());
      main.current?.focus();
    }
    window.addEventListener("hashchange", navigate);
    return () => window.removeEventListener("hashchange", navigate);
  }, []);

  async function signIn(event?: FormEvent<HTMLFormElement>) {
    event?.preventDefault();
    setPending(true);
    setError("");
    try {
      if (settings?.oidc) {
        await startOIDC(settings.oidc);
        return;
      }
      if (!event) return;
      const password = new FormData(event.currentTarget).get("password");
      event.currentTarget.reset();
      if (typeof password === "string")
        setSession(await passwordSession(password));
    } catch (error) {
      setError(message(error));
    } finally {
      setPending(false);
    }
  }

  async function signOut() {
    setSigningOut(true);
    setError("");
    try {
      if (settings?.oidc?.server_side && session) {
        await request("admin/x/v1/oidc/logout", session, { method: "POST" });
      }
      setSession(undefined);
      history.replaceState(null, "", location.pathname);
      setView("status");
      setTraceTarget(undefined);
    } catch (error) {
      setError(message(error));
    } finally {
      setSigningOut(false);
    }
  }

  const activeView =
    views.find((item) => item.key === view)?.admin && session?.role !== "admin"
      ? "status"
      : view;
  const instance = settings?.instance_name;
  if (!session)
    return (
      <main className="login">
        <div className="login-card">
          <Brand />
          <h1>{instance || "Administration console"}</h1>
          {instance && <p className="muted">Administration console</p>}
          {error && !(settings && !settings.oidc) && (
            <Notice error>{error}</Notice>
          )}
          {!settings &&
            (pending ? (
              <Notice>Connecting to the instance…</Notice>
            ) : (
              <button
                className="primary"
                onClick={() => {
                  setError("");
                  setPending(true);
                  setReload((value) => value + 1);
                }}
              >
                Retry connection
              </button>
            ))}
          {settings?.oidc && (
            <button
              className="primary"
              disabled={pending}
              onClick={() => signIn()}
            >
              {pending
                ? "Signing in…"
                : settings.oidc.display_name || "Sign in with OIDC"}
            </button>
          )}
          {settings && !settings.oidc && (
            <form onSubmit={signIn}>
              <Field title="Admin password">
                <input
                  type="password"
                  name="password"
                  autoComplete="current-password"
                  required
                />
              </Field>
              {error && <Notice error>{error}</Notice>}
              <button className="primary" disabled={pending}>
                {pending ? "Signing in…" : "Sign in"}
              </button>
            </form>
          )}
        </div>
      </main>
    );

  return (
    <div className="shell">
      <a
        className="skip"
        href="#main"
        onClick={(event) => {
          event.preventDefault();
          main.current?.focus();
        }}
      >
        Skip to content
      </a>
      <header className="top">
        <Brand />
        <div className="top-context">
          {instance && <strong className="instance">{instance}</strong>}
          <span className="badge">
            {settings?.insecure
              ? "Insecure mode"
              : session.role === "admin"
                ? "Administrator"
                : "Viewer"}
          </span>
          {!settings?.insecure && (
            <button disabled={signingOut} onClick={signOut}>
              Sign out
            </button>
          )}
        </div>
      </header>
      <nav className="nav" aria-label="Administration">
        {views
          .filter((item) => !item.admin || session.role === "admin")
          .map((item) => (
            <a
              key={item.key}
              href={`#${item.key}`}
              aria-current={activeView === item.key ? "page" : undefined}
            >
              {item.title}
            </a>
          ))}
      </nav>
      <main id="main" ref={main} tabIndex={-1} className="workspace">
        {error && <Notice error>{error}</Notice>}
        {signingOut ? (
          <Notice>Signing out…</Notice>
        ) : (
          <>
            {activeView === "status" && <Status session={session} />}
            {activeView === "inspect" && (
              <Inspect
                session={session}
                openTrace={(target) => {
                  setTraceTarget(target);
                  location.hash = "trace";
                }}
              />
            )}
            {activeView === "trace" && session.role === "admin" && (
              <Trace session={session} initialTarget={traceTarget} />
            )}
            {activeView === "analytics" && <Analytics session={session} />}
            {activeView === "config" && <Settings session={session} />}
            {activeView === "snapshots" && <Snapshots session={session} />}
            {activeView === "audit" && <Audit session={session} />}
          </>
        )}
      </main>
    </div>
  );
}

const root = document.getElementById("root");
if (root) createRoot(root).render(<App />);
