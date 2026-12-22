import { Navigate, useLocation } from "react-router-dom";

/** Sends old settings addresses to the current ones. */
export function LegacySettingsRedirect() {
  const { pathname, search, hash } = useLocation();
  const path = pathname.replace(/^\/configuracoes(?=\/)/, "").replace(/^\/open-banking(?=\/|$)/, "/conexoes");
  return <Navigate replace to={{ pathname: `/configuracoes${path}`, search, hash }} />;
}
