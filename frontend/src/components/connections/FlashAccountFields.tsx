import type { FlashAccount } from "../../api/connectionSettings";
import { useTimezone } from "../../hooks/useTimezone";
import { useTranslation } from "../../i18n/context";
import { formatLocalDay } from "../../presentation/dates";
import { formatBRL } from "../../presentation/money";
import { Input } from "../ui";

/** Names the benefits and picks which become accounts. The balance is what tells them apart. */
export function FlashAccountFields({
  accounts,
  onChange,
}: {
  accounts: FlashAccount[];
  onChange: (account: FlashAccount) => void;
}) {
  const { t, language } = useTranslation();
  const timezone = useTimezone();
  return (
    <fieldset className="flash-accounts">
      <legend className="form-field-label">{t("flashAccounts")}</legend>
      <p className="connection-hint">{t("flashAccountsHint")}</p>
      {accounts.map((account, index) => (
        <div key={account.id} className="flash-account">
          <input
            type="checkbox"
            aria-label={t("importNamed", { name: account.name })}
            checked={account.selected}
            disabled={account.imported}
            onChange={(event) => onChange({ ...account, selected: event.target.checked })}
          />
          <div>
            <Input
              aria-label={t("flashAccountName", { number: index + 1 })}
              value={account.name}
              maxLength={60}
              onChange={(event) => onChange({ ...account, name: event.target.value })}
            />
            <span className="connection-hint">
              {[
                account.balance === null ? t("unknownBalance") : formatBRL(account.balance),
                t("lastMovementOn", { date: formatLocalDay(account.last_movement, timezone, language) }),
                account.company,
              ]
                .filter(Boolean)
                .join(" · ")}
            </span>
          </div>
        </div>
      ))}
    </fieldset>
  );
}
