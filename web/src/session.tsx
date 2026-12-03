import { createContext, useContext } from "react";
import type {
  Capabilities,
  K8sList,
  OpenAPIDocument,
  VersionInfo,
  Whoami,
} from "./api";
import type { Account } from "./auth";

export interface SessionValue {
  whoami: Whoami;
  account: Account | undefined;
  capabilities: Capabilities | undefined;
  openapi: OpenAPIDocument | undefined;
  workspaces: K8sList | undefined;
  namespaces: string[];
  workspace: string | undefined;
  setWorkspace: (namespace: string | undefined) => void;
  version: VersionInfo | undefined;
  /** Re-run /v1/whoami after switching accounts. */
  reloadIdentity: () => void;
}

export const SessionContext = createContext<SessionValue | null>(null);

export function useSession(): SessionValue {
  const value = useContext(SessionContext);
  if (!value) {
    throw new Error("useSession must be used inside the authenticated console shell");
  }
  return value;
}
