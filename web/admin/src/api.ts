import { OidcClient, WebStorageStateStore } from "oidc-client-ts";

export type Role = "admin" | "viewer";
export type Target = { type: "user" | "channel"; entity: string };
export type OIDC = {
  display_name: string;
  issuer: string;
  client_id: string;
  redirect_uri: string;
  scopes: string[];
  server_side: boolean;
};
export type Init = {
  authenticated: boolean;
  insecure: boolean;
  instance_name?: string;
  role?: Role;
  oidc?: OIDC;
};
export type Session = {
  role: Role;
  authorization?: string;
  csrf?: string;
};

const base = new URL(".", document.baseURI);

export function endpoint(path: string) {
  return new URL(path, base).href;
}

export class RequestError extends Error {
  constructor(public readonly status: number) {
    super(
      (
        {
          400: "The server rejected the request.",
          401: "Sign in to continue.",
          403: "Your session cannot perform this request.",
          404: "This feature or record is unavailable.",
          429: "Too many requests. Try again shortly.",
          503: "The server could not serve this request. Try again shortly.",
        } as Record<number, string>
      )[status] ?? `Request failed (HTTP ${status}).`,
    );
  }
}

export function message(error: unknown) {
  return error instanceof Error ? error.message : "The request failed.";
}

export async function request(
  path: string,
  session?: Session,
  options: RequestInit = {},
) {
  const headers = new Headers(options.headers);
  if (session?.authorization)
    headers.set("Authorization", session.authorization);
  if (session?.csrf && options.method === "POST")
    headers.set("X-CSRF-Token", session.csrf);
  const response = await fetch(endpoint(path), {
    ...options,
    headers,
    cache: "no-store",
    credentials: "same-origin",
    redirect: "error",
  });
  if (!response.ok) throw new RequestError(response.status);
  return response;
}

export async function read<T>(
  path: string,
  session?: Session,
  options?: RequestInit,
): Promise<T> {
  const response = await request(path, session, options);
  return response.json();
}

export function post(body: unknown): RequestInit {
  return {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  };
}

export async function command<T>(
  session: Session,
  method: string,
  params = {},
  signal?: AbortSignal,
) {
  const reply = await read<{
    result?: T;
    error?: { code: number; message: string };
  }>("admin/api", session, { ...post({ method, params }), signal });
  if (reply.error)
    throw new Error(`${reply.error.message} (code ${reply.error.code})`);
  return reply.result;
}

function oidcClient(settings: OIDC) {
  const redirect = new URL(settings.redirect_uri);
  if (redirect.origin !== location.origin)
    throw new Error("The OIDC callback must use this console’s origin.");
  return new OidcClient({
    authority: settings.issuer,
    client_id: settings.client_id,
    redirect_uri: settings.redirect_uri,
    response_type: "code",
    scope: settings.scopes.join(" "),
    stateStore: new WebStorageStateStore({
      store: sessionStorage,
      prefix: `cedrazeka:${base.pathname}:`,
    }),
  });
}

export async function startOIDC(settings: OIDC) {
  if (settings.server_side) {
    location.assign(endpoint("admin/x/v1/oidc/login"));
    return;
  }
  const client = oidcClient(settings);
  await client.clearStaleState();
  const login = await client.createSigninRequest({
    nonce: crypto.randomUUID(),
  });
  location.assign(login.url);
}

export async function restoreSession(init: Init): Promise<Session | undefined> {
  if (init.oidc) {
    const callback = new URL(location.href);
    const returnedCode =
      callback.searchParams.has("code") || callback.searchParams.has("error");
    let authorization: string | undefined;
    if (!init.oidc.server_side && returnedCode) {
      // Remove transient credentials from the visible URL before exchanging the code.
      const cleanURL = new URL(callback);
      for (const key of [
        "code",
        "state",
        "error",
        "error_description",
        "error_uri",
        "session_state",
        "iss",
      ]) {
        cleanURL.searchParams.delete(key);
      }
      history.replaceState(null, "", cleanURL);
      try {
        const response = await oidcClient(init.oidc).processSigninResponse(
          callback.href,
        );
        if (!response.access_token)
          throw new Error("OIDC response is missing an access token");
        authorization = `Bearer ${response.access_token}`;
      } catch {
        throw new Error(
          "The identity provider sign-in failed. Start a new sign-in.",
        );
      }
    } else if (!init.authenticated) {
      return undefined;
    }

    const details = await read<{ role: Role; csrf_token?: string }>(
      "admin/x/v1/oidc/session",
      { role: "viewer", authorization },
    );
    return { role: details.role, authorization, csrf: details.csrf_token };
  }
  if (init.authenticated || init.insecure)
    return { role: init.role ?? "admin" };
}

export async function passwordSession(password: string): Promise<Session> {
  const result = await read<{ token: string }>("admin/auth", undefined, {
    method: "POST",
    body: new URLSearchParams({ password }),
  });
  return { role: "admin", authorization: `token ${result.token}` };
}

export function download(data: Blob, filename: string) {
  const url = URL.createObjectURL(data);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  anchor.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}
