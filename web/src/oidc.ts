/**
 * Stateless OIDC Authorization Code + PKCE for the browser console.
 *
 * kubeport never stores a session server-side: the browser obtains an access
 * token directly from the enterprise IdP and sends it as a Bearer credential.
 * The gateway verifies it against the IdP's JWKS and maps claims to a
 * namespace-scoped Principal.
 */

import { assertSafeOIDCEndpoint, oidcDiscovery, type AuthConfig } from "./api";
import { saveAccount, type Account } from "./auth";

const PENDING_KEY = "kp.oidc.pending";

/** Where a failed callback parks its message for the login page to show. */
export const OIDC_ERROR_KEY = "kp.oidc.error";

interface PendingLogin {
  verifier: string;
  state: string;
  nonce: string;
  redirectUri: string;
  issuer: string;
  clientId: string;
  createdAt: number;
}

function base64url(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) {
    binary += String.fromCharCode(byte);
  }
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function randomString(length = 48): string {
  const bytes = new Uint8Array(length);
  crypto.getRandomValues(bytes);
  return base64url(bytes);
}

async function challengeFor(verifier: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier));
  return base64url(new Uint8Array(digest));
}

/** The redirect URI registered with the IdP. Fragments are not allowed. */
export function callbackURL(configured?: string): string {
  if (configured) {
    return configured;
  }
  const path = window.location.pathname.replace(/\/auth\/callback\/?.*$/, "/");
  return `${window.location.origin}${path.endsWith("/") ? path : `${path}/`}auth/callback`;
}

export async function startOIDCLogin(oidc: NonNullable<AuthConfig["oidc"]>): Promise<void> {
  if (!oidc.issuer || !oidc.clientId) {
    throw new Error("OIDC is enabled but issuer/clientId is missing from /v1/auth/config");
  }
  const discovery = await oidcDiscovery(oidc.issuer);
  if (!discovery.authorization_endpoint) {
    throw new Error("the IdP discovery document has no authorization_endpoint");
  }
  const authEndpoint = assertSafeOIDCEndpoint(discovery.authorization_endpoint, "authorization_endpoint");
  const verifier = randomString();
  const state = randomString(24);
  const nonce = randomString(24);
  const redirectUri = callbackURL(oidc.redirectUri);
  const pending: PendingLogin = {
    verifier,
    state,
    nonce,
    redirectUri,
    issuer: oidc.issuer,
    clientId: oidc.clientId,
    createdAt: Date.now(),
  };
  sessionStorage.setItem(PENDING_KEY, JSON.stringify(pending));

  const params = new URLSearchParams({
    response_type: "code",
    client_id: oidc.clientId,
    redirect_uri: redirectUri,
    scope: (oidc.scopes && oidc.scopes.length ? oidc.scopes : ["openid", "profile", "email"]).join(" "),
    state,
    nonce,
    code_challenge: await challengeFor(verifier),
    code_challenge_method: "S256",
  });
  window.location.assign(`${authEndpoint}${authEndpoint.includes("?") ? "&" : "?"}${params.toString()}`);
}

function readPending(): PendingLogin | undefined {
  try {
    const raw = sessionStorage.getItem(PENDING_KEY);
    if (!raw) {
      return undefined;
    }
    const pending = JSON.parse(raw) as PendingLogin;
    // Abandon stale attempts after ten minutes.
    if (Date.now() - pending.createdAt > 10 * 60_000) {
      sessionStorage.removeItem(PENDING_KEY);
      return undefined;
    }
    return pending;
  } catch {
    return undefined;
  }
}

/** Decode a JWT payload without verifying it (the server verifies signatures). */
function jwtSubject(token: string): string | undefined {
  const parts = token.split(".");
  if (parts.length !== 3) {
    return undefined;
  }
  try {
    const b64 = parts[1].replace(/-/g, "+").replace(/_/g, "/");
    const padded = b64.padEnd(b64.length + ((4 - (b64.length % 4)) % 4), "=");
    const raw = atob(padded);
    const payload = JSON.parse(raw) as { sub?: string; preferred_username?: string; email?: string };
    return payload.preferred_username || payload.email || payload.sub;
  } catch {
    return undefined;
  }
}

export interface CallbackResult {
  account?: Account;
  error?: string;
}

/** Complete the redirect leg: exchange the code, persist the new identity. */
export async function completeOIDCLogin(search: string): Promise<CallbackResult> {
  const params = new URLSearchParams(search);
  const code = params.get("code");
  const state = params.get("state");
  const oidcError = params.get("error");
  if (oidcError) {
    return { error: params.get("error_description") || oidcError };
  }
  if (!code) {
    return { error: "the IdP redirect carried no authorization code" };
  }
  const pending = readPending();
  if (!pending) {
    return { error: "no pending OIDC login (the attempt expired or storage was cleared)" };
  }
  if (state !== pending.state) {
    return { error: "OIDC state mismatch; the redirect may have been tampered with" };
  }
  sessionStorage.removeItem(PENDING_KEY);

  try {
    const discovery = await oidcDiscovery(pending.issuer);
    if (!discovery.token_endpoint) {
      return { error: "the IdP discovery document has no token_endpoint" };
    }
    const tokenEndpoint = assertSafeOIDCEndpoint(discovery.token_endpoint, "token_endpoint");
    const body = new URLSearchParams({
      grant_type: "authorization_code",
      code,
      client_id: pending.clientId,
      redirect_uri: pending.redirectUri,
      code_verifier: pending.verifier,
    });
    const res = await fetch(tokenEndpoint, {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body,
    });
    if (!res.ok) {
      return { error: `token exchange failed with HTTP ${res.status}` };
    }
    const token = (await res.json()) as {
      access_token?: string;
      id_token?: string;
      refresh_token?: string;
      expires_in?: number;
      scope?: string;
    };
    if (!token.access_token) {
      return { error: "the IdP returned no access_token" };
    }
    if (token.id_token && pending.nonce) {
      const idParts = token.id_token.split(".");
      if (idParts.length === 3) {
        try {
          const b64 = idParts[1].replace(/-/g, "+").replace(/_/g, "/");
          const padded = b64.padEnd(b64.length + ((4 - (b64.length % 4)) % 4), "=");
          const claims = JSON.parse(atob(padded)) as { nonce?: string };
          if (claims.nonce && claims.nonce !== pending.nonce) {
            return { error: "OIDC nonce mismatch; the id_token may have been replayed" };
          }
        } catch {
          return { error: "the IdP returned an unreadable id_token" };
        }
      }
    }
    const user = jwtSubject(token.access_token) || "oidc-user";
    const account: Account = {
      id: `oidc-${pending.clientId}-${user}`,
      label: user,
      kind: "oidc",
      token: token.access_token,
      refreshToken: token.refresh_token,
      user,
      issuer: pending.issuer,
      clientId: pending.clientId,
      scope: token.scope,
      expiresAt: token.expires_in ? Date.now() + token.expires_in * 1000 : undefined,
    };
    saveAccount(account);
    return { account };
  } catch (error) {
    return { error: error instanceof Error ? error.message : String(error) };
  }
}

/** Verify a pasted API key before persisting it. */
export async function verifyToken(token: string): Promise<import("./api").Whoami> {
  const res = await fetch("/v1/whoami", {
    headers: { Accept: "application/json", Authorization: `Bearer ${token.trim()}` },
  });
  if (!res.ok) {
    let body = null;
    try {
      body = await res.json();
    } catch {
      body = null;
    }
    const message =
      typeof body === "object" && body && "message" in body
        ? String((body as { message?: string }).message)
        : `HTTP ${res.status}`;
    throw new Error(message);
  }
  return (await res.json()) as import("./api").Whoami;
}
