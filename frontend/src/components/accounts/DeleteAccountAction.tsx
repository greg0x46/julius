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
import {
  BankOutlined, DeleteOutlined, FundOutlined, LinkOutlined, RedoOutlined,
  RightOutlined, SwapOutlined, TransactionOutlined, WalletOutlined, WarningOutlined,
} from "../ui/icons";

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

const linkedEffects = [
  ["adjustments", WalletOutlined, "deleteAccountOneAdjustment", "deleteAccountAdjustments"],
  ["transfers", SwapOutlined, "deleteAccountOneTransfer", "deleteAccountTransfers"],
  ["payable_links", LinkOutlined, "deleteAccountOnePayment", "deleteAccountPayableLinks"],
  ["reconciliations", RedoOutlined, "deleteAccountOneOccurrence", "deleteAccountReconciliations"],
] as const;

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
    <div className="account-delete-review">
      <div className="account-delete-identity">
        <BankOutlined aria-hidden="true" />
        <strong>{plan.name || name}</strong>
      </div>
      <ul>
        <li>
          <TransactionOutlined aria-hidden="true" />
          {plan.transactions === 1 ? t("deleteAccountOneTransaction") : t("deleteAccountTransactions", { count: plan.transactions })}
        </li>
        <li><FundOutlined aria-hidden="true" />{t("deleteAccountBalance")}</li>
        {linkedEffects.map(([field, Icon, one, many]) => {
          const count = plan[field];
          return count > 0 && (
            <li key={field}>
              <Icon aria-hidden="true" />
              {t(count === 1 ? one : many, { count })}
            </li>
          );
        })}
      </ul>
      <p><WarningOutlined aria-hidden="true" />{t("irreversibleAction")}</p>
    </div>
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
    <>
      {account.origin !== "manual" && (
        <span className="account-delete-hint">{t("deleteAccountReviewHint")}</span>
      )}
      <Button
        className="account-delete-trigger"
        danger
        icon={<DeleteOutlined aria-hidden="true" />}
        loading={planning.isPending || removal.isPending}
        onClick={() => {
          removal.reset();
          // Drop the callback if the user leaves while the plan is loading.
          planning.mutate(undefined, { onSuccess: ask });
        }}
      >
        {t("deleteFinancialAccount")}
      </Button>
      {error && <Alert type="error" showIcon message={error.message} />}
      {blockers.length > 0 && (
        <div className="account-delete-blockers" role="status">
          <strong><LinkOutlined aria-hidden="true" />{t("deleteAccountBlocked")}</strong>
          <ul>
            {blockers.map((blocker) => {
              const label = blocker.name || t("descriptionNotProvided");
              const descriptionId = `blocker-${blocker.kind}-${blocker.id}`;
              return (
                <li key={`${blocker.kind}-${blocker.id}`}>
                  <Link to={blockerPath(blocker, account.id)} aria-label={label} aria-describedby={descriptionId}>
                    <span>
                      {label}
                      <small id={descriptionId}>
                        {t(blockerLabel[blocker.kind])}
                        {blocker.occurred_at && ` · ${formatDate(blocker.occurred_at, timezone, language)}`}
                      </small>
                    </span>
                    <RightOutlined aria-hidden="true" />
                  </Link>
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </>
  );
}
