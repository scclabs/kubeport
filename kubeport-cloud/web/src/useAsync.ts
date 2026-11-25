/**
 * useAsync: one fetch per dependency change, with the three states the views
 * need (pending, data, error) and no cache.
 *
 * A cache would only show the operator something older than the cluster knows,
 * so there is deliberately none here. The `alive` flag is what keeps a slow
 * response for a cluster you have already navigated away from from painting
 * over the page you are on now.
 */

import { useCallback, useEffect, useState } from "react";
import { describe } from "./api";

export interface AsyncError {
  message: string;
  hint?: string;
  code: string;
}

export interface AsyncState<T> {
  data?: T;
  error?: AsyncError;
  pending: boolean;
  reload: () => void;
}

export function useAsync<T>(fn: () => Promise<T>, deps: readonly unknown[]): AsyncState<T> {
  const [data, setData] = useState<T | undefined>(undefined);
  const [err, setErr] = useState<AsyncError | undefined>(undefined);
  const [pending, setPending] = useState(true);
  const [nonce, setNonce] = useState(0);

  useEffect(() => {
    let alive = true;
    setPending(true);
    setErr(undefined);
    // The caller's `deps` is the contract: when it changes the resource is a
    // different one, so re-fetch. `nonce` is the manual reload lever.
    Promise.resolve()
      .then(fn)
      .then((value) => {
        if (!alive) {
          return;
        }
        setData(value);
        setPending(false);
      })
      .catch((error: unknown) => {
        if (!alive) {
          return;
        }
        setErr(describe(error));
        setPending(false);
      });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, nonce]);

  const reload = useCallback(() => setNonce((n) => n + 1), []);
  return { data, error: err, pending, reload };
}
