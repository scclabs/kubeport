/**
 * useMutation: one write at a time, with the three states a control needs.
 *
 * Every write in this console obeys the same contract:
 *
 *   - the button is disabled while the request is in flight, so a double click
 *     cannot submit twice;
 *   - the error is kp-apiserver's structured one (`code`, `message`, `hint`) with
 *     both parts kept, because the hint is what tells an operator what to do
 *     next;
 *   - `success` is set only from the server's answer — never before it — and
 *     the view refreshes as a side effect of that answer.
 *
 * There is no retry here on purpose. A mutation that can succeed on retry
 * carries an idempotency key (create) or is idempotent by nature (apply,
 * delete); one that cannot should be re-run by the person who can see what
 * actually happened.
 */

import { useCallback, useEffect, useRef, useState } from "react";
import { describe } from "./api";
import type { AsyncError } from "./useAsync";

/** A one-shot result, timed out: the previous outcome is stale by then. */
const SUCCESS_TTL_MS = 6_000;

export interface MutationState<A> {
  pending: boolean;
  error?: AsyncError;
  success?: string;
  /**
   * run invokes the mutation with an argument, so the callback reads the state
   * of the click that submitted it rather than whatever the last render left
   * in a closure. A throw is captured and shown, never rethrown.
   */
  run: (label: string, arg: A) => void;
  reset: () => void;
}

export function useMutation<A, T>(
  fn: (arg: A) => Promise<T>,
  onSuccess: (result: T, arg: A) => void,
): MutationState<A> {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<AsyncError | undefined>(undefined);
  const [success, setSuccess] = useState<string | undefined>(undefined);
  const [call, setCall] = useState<{ label: string; arg: A } | undefined>(undefined);
  // The fn and callback are recreated each render (they close over form
  // state); the refs keep the invocation pointed at the latest one without
  // making `run` unstable. The argument itself travels through state.
  const fnRef = useRef(fn);
  const okRef = useRef(onSuccess);
  fnRef.current = fn;
  okRef.current = onSuccess;
  // StrictMode runs every effect twice on mount to surface missing cleanups.
  // The first pass has already sent the request by the time the second one
  // runs, so the second pass must not send it again — but the first pass's
  // answer must still land, which is why the settle handlers below are not
  // gated on the cleanup. A duplicate POST is a duplicate build, a duplicate
  // invite; a duplicate reply is only a re-render.
  const fired = useRef<{ label: string; arg: A } | undefined>(undefined);
  // Set by an effect that outlives every call: a settle after unmount has no
  // view to paint into. It is declared before the call effect so a StrictMode
  // remount re-arms it before any submission runs.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  useEffect(() => {
    if (!call || fired.current === call) {
      return;
    }
    fired.current = call;
    setPending(true);
    setError(undefined);
    setSuccess(undefined);
    fnRef
      .current(call.arg)
      .then((result) => {
        if (!mounted.current) {
          return;
        }
        okRef.current(result, call.arg);
        setSuccess(call.label);
      })
      .catch((err: unknown) => {
        if (mounted.current) {
          setError(describe(err));
        }
      })
      .finally(() => {
        if (mounted.current) {
          setPending(false);
        }
      });
    // `fnRef` is deliberately not a dependency: a new call is the only trigger.
  }, [call]);

  // The success line ages out so a page does not claim "saved" forever, long
  // after the object may have been changed by someone else.
  useEffect(() => {
    if (!success) {
      return;
    }
    const timer = window.setTimeout(() => setSuccess(undefined), SUCCESS_TTL_MS);
    return () => window.clearTimeout(timer);
  }, [success]);

  const run = useCallback((label: string, arg: A) => {
    // A fresh object identity per call, so clicking the same button twice
    // re-runs the effect instead of being deduplicated by React.
    setCall({ label, arg });
  }, []);

  const reset = useCallback(() => {
    setError(undefined);
    setSuccess(undefined);
  }, []);

  return { pending, error, success, run, reset };
}

/** errorLine renders a mutation's structured failure as one actionable line. */
export function errorLine(err: AsyncError): string {
  return err.hint ? `${err.code}: ${err.message} — ${err.hint}` : `${err.code}: ${err.message}`;
}
