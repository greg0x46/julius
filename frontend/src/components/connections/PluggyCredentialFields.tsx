import { useTranslation } from "../../i18n/context";
import { FormField } from "../forms/FormField";
import { Input } from "../ui";

export interface PluggyCredentials {
  clientId: string;
  clientSecret: string;
}

export function PluggyCredentialFields({
  value,
  onChange,
}: {
  value: PluggyCredentials;
  onChange: (value: PluggyCredentials) => void;
}) {
  const { t } = useTranslation();
  return (
    <>
      <p className="connection-hint">{t("pluggyCredentialsHint")}</p>
      <FormField label="Client ID" htmlFor="pluggy-client-id">
        <Input
          id="pluggy-client-id"
          autoComplete="off"
          value={value.clientId}
          onChange={(event) => onChange({ ...value, clientId: event.target.value })}
        />
      </FormField>
      <FormField label="Client secret" htmlFor="pluggy-client-secret">
        <Input.Password
          id="pluggy-client-secret"
          autoComplete="off"
          value={value.clientSecret}
          onChange={(event) => onChange({ ...value, clientSecret: event.target.value })}
        />
      </FormField>
    </>
  );
}
