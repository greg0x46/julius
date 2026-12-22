import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "react-router-dom";

import { deleteAccount, getAccountDeletion } from "../../api/accounts";
import type { Account, AccountDeletion, AccountDeletionBlocker } from "../../api/contracts";
import { invalidateAfterAccountDeletion } from "../../api/queryKeys";
import { useTimezone } from "../../hooks/useTimezone";
import { useTranslation } from "../../i18n/context";
import { formatDate } from "../../presentation/dates";
import { useConfirm } from "../shared/useConfirm";
import { useFeedback } from "../shared/useFeedback";
import { Alert, Button } from "../ui";

function blockerPath(blocker: AccountDeletionBlocker, accountId: string): string {
  switch (blocker.kind) {
    case "investment_link":
      return `/transacoes?${new URLSearchParams({ period: "all", account_ids: accountId, description: blocker.name })}`;
    case "investment_account":
      return "/investimentos";
    case "recurring_commitment":
      return "/recorrencias";
  }
}

const blockerLabel = {
  investment_link: "deleteAccountBlockedByInvestmentLink",
  investment_account: "deleteAccountBlockedByInvestmentAccount",
  recurring_commitment: "deleteAccountBlockedByRecurrence",
} as const;

/** Deletes a manual or file account: reads what goes first, then asks. */
export function DeleteAccountAction({ account }: { account: Account }) {
  const { t, language } = useTranslation();
  const timezone = useTimezone();
  const client = useQueryClient();
  const navigate = useNavigate();
  const confirm = useConfirm();
  const feedback = useFeedback();
  const name = account.name ?? t("unnamedAccount");

  const removal = useMutation({
    mutationFn: () => deleteAccount(account.id),
    onSuccess: () => {
      feedback.success(t("accountDeleted"));
      // Leave first: this page's own queries would answer 404 now.
      void navigate("/contas-e-cartoes", { replace: true });
      void invalidateAfterAccountDeletion(client);
    },
  });
  const effects = (plan: AccountDeletion) => (
    <>
      <p>{t("deleteAccountName", { name })}</p>
      <ul>
        <li>{plan.transactions === 1 ? t("deleteAccountOneTransaction") : t("deleteAccountTransactions", { count: plan.transactions })}</li>
        <li>{t("deleteAccountBalance")}</li>
        {plan.adjustments > 0 && <li>{t("deleteAccountAdjustments", { count: plan.adjustments })}</li>}
        {plan.transfers > 0 && <li>{t("deleteAccountTransfers", { count: plan.transfers })}</li>}
        {plan.payable_links > 0 && <li>{t("deleteAccountPayableLinks", { count: plan.payable_links })}</li>}
        {plan.reconciliations > 0 && <li>{t("deleteAccountReconciliations", { count: plan.reconciliations })}</li>}
      </ul>
      <p>{t("irreversibleAction")}</p>
    </>
  );
  const planning = useMutation({ mutationFn: () => getAccountDeletion(account.id) });
  const ask = (plan: AccountDeletion) => {
    if (plan.blockers.length > 0) return;
    confirm({
      title: t("deleteAccountQuestion"),
      description: effects(plan),
      okText: t("deleteFinancialAccount"),
      // The failure is shown on the page, so the dialog closes either way.
      onConfirm: () => removal.mutateAsync().catch(() => undefined),
    });
  };

  if (!account.deletable) return null;
  const blockers = planning.data?.blockers ?? [];
  const error = removal.error ?? planning.error;
  return (
    <div style={{ marginBlock: 16 }}>
      {error && <Alert type="error" showIcon message={error.message} />}
      {blockers.length > 0 && (
        <Alert
          type="warning"
          showIcon
          message={t("deleteAccountBlocked")}
          description={
            <ul>
              {blockers.map((blocker) => (
                <li key={`${blocker.kind}-${blocker.id}`}>
                  {t(blockerLabel[blocker.kind])}{" "}
                  <Link to={blockerPath(blocker, account.id)}>{blocker.name || t("descriptionNotProvided")}</Link>
                  {blocker.occurred_at && ` · ${formatDate(blocker.occurred_at, timezone, language)}`}
                </li>
              ))}
            </ul>
          }
        />
      )}
      <Button danger loading={planning.isPending || removal.isPending} onClick={() => {
        removal.reset();
        // Passed here, not to useMutation: this one is dropped if the page is left.
        planning.mutate(undefined, { onSuccess: ask });
      }}>
        {t("deleteFinancialAccount")}
      </Button>
    </div>
  );
}
