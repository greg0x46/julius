import { useCallback, useEffect, useState } from "react";

import { useTranslation } from "../../i18n/context";
import { FormField } from "../forms/FormField";
import { Alert, Input, Typography } from "../ui";
import { FLASH_ORIGIN, FLASH_READY, FLASH_SESSION, FLASH_SNIPPET, flashBookmarklet } from "./flashBookmarklet";

interface FlashFieldsProps {
  session: string;
  onSessionChange: (session: string) => void;
  startDate: string;
  onStartDateChange: (date: string) => void;
}

/** Gets the owner's Flash web session, through the bookmark or pasted by hand. */
export function FlashFields({ session, onSessionChange, startDate, onStartDateChange }: FlashFieldsProps) {
  const { t } = useTranslation();
  const [received, setReceived] = useState(false);

  // React refuses javascript: URLs in props, so the bookmark's is set on the node.
  const bookmark = useCallback(
    (node: HTMLAnchorElement | null) =>
      node?.setAttribute(
        "href",
        flashBookmarklet(window.location.origin, {
          wrongSite: t("flashBookmarkWrongSite"),
          signedOut: t("flashBookmarkSignedOut"),
          popupBlocked: t("flashBookmarkBlocked"),
        }),
      ),
    [t],
  );

  // Opened by the bookmark: ask the Flash tab for the session. It only fills
  // the form; saving stays an explicit click.
  useEffect(() => {
    const opener = window.opener as Window | null;
    if (!opener || window.location.hash !== "#flash") return;
    const receive = (event: MessageEvent) => {
      const data = event.data as { type?: unknown; session?: unknown } | null;
      if (event.origin !== FLASH_ORIGIN || event.source !== opener) return;
      if (data?.type !== FLASH_SESSION || typeof data.session !== "string") return;
      onSessionChange(data.session);
      setReceived(true);
    };
    window.addEventListener("message", receive);
    opener.postMessage(FLASH_READY, FLASH_ORIGIN);
    return () => window.removeEventListener("message", receive);
  }, [onSessionChange]);

  return (
    <>
      {received ? (
        <Alert type="success" message={t("flashReceived")} description={t("flashReceivedHint")} />
      ) : (
        <>
          <ol className="connection-steps">
            <li>
              {t("flashStepBookmark")}
              <a ref={bookmark} className="ui-btn ui-btn-default" onClick={(event) => event.preventDefault()}>
                {t("flashBookmark")}
              </a>
            </li>
            <li>
              <a href={FLASH_ORIGIN} target="_blank" rel="noreferrer">
                {t("flashStepLogin")}
              </a>
            </li>
            <li>{t("flashStepClick")}</li>
          </ol>
          <details className="connection-more">
            <summary>{t("flashManual")}</summary>
            <p>{t("flashStepConsole")}</p>
            <Typography.Text copyable code>
              {FLASH_SNIPPET}
            </Typography.Text>
            <FormField label={t("flashSessionLabel")} htmlFor="flash-session">
              <Input.Password
                id="flash-session"
                autoComplete="off"
                value={session}
                onChange={(event) => onSessionChange(event.target.value)}
              />
            </FormField>
          </details>
        </>
      )}
      <FormField label={t("flashStartDate")} htmlFor="flash-start-date" hint={t("flashStartDateHint")}>
        <Input
          id="flash-start-date"
          type="date"
          value={startDate}
          onChange={(event) => onStartDateChange(event.target.value)}
        />
      </FormField>
    </>
  );
}
