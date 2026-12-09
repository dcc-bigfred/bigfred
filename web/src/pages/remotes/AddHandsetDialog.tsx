import { useEffect, useState } from "react";
import {
  Alert,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  Stack,
  Tab,
  Tabs,
  TextField,
  Typography,
} from "@mui/material";
import { useTranslation } from "react-i18next";

import {
  REMOTE_HANDSET_BRAKE_SECS_DEFAULT,
  REMOTE_HANDSET_BRAKE_SECS_MAX,
  REMOTE_HANDSET_BRAKE_SECS_MIN,
  REMOTE_PROTOCOL_Z21,
  useCancelRemotePairing,
  useStartRemotePairing,
  type RemotePendingPairing,
  type RemoteProtocol,
  type RemoteScope,
  type RemoteStatus,
} from "../../api/remotes";
import { useApiErrorText } from "../../hooks/useApiErrorText";
import { useNow } from "../../hooks/useNow";
import { codeWasUsed } from "../../utils/handsets";
import { formatZ21PairingCodeLines } from "../../utils/z21Pairing";
import VehicleScopeFields, { isScopeValid } from "./VehicleScopeFields";

interface Props {
  layoutId: number;
  csId: number;
  status: RemoteStatus;
  protocols: RemoteProtocol[];
  onClose: () => void;
}

/** Makes a pairing code, shows it, and closes when a handset has used it. */
export default function AddHandsetDialog({ layoutId, csId, status, protocols, onClose }: Props) {
  const { t } = useTranslation(["remotes", "common"]);
  const errorText = useApiErrorText();
  const start = useStartRemotePairing(layoutId, csId);
  const cancel = useCancelRemotePairing(layoutId, csId);

  const [protocol, setProtocol] = useState<RemoteProtocol>(protocols[0]);
  const [scope, setScope] = useState<RemoteScope>({ allowAllVehicles: true, vehicleIds: [] });
  const [brakeSecs, setBrakeSecs] = useState(String(REMOTE_HANDSET_BRAKE_SECS_DEFAULT));
  // A code made earlier, maybe in another tab, is shown again.
  const [code, setCode] = useState<RemotePendingPairing | null>(status.pendingPairing);

  const used = code != null && codeWasUsed(code, status.pendingPairing, status.handsets);
  useEffect(() => {
    if (used) onClose();
  }, [used, onClose]);

  const busy = start.isPending || cancel.isPending;
  const brake = Number(brakeSecs);
  const brakeValid =
    Number.isInteger(brake) &&
    brake >= REMOTE_HANDSET_BRAKE_SECS_MIN &&
    brake <= REMOTE_HANDSET_BRAKE_SECS_MAX;

  const create = () =>
    start.mutate(
      { ...scope, protocol, handsetBrakeSecs: brake },
      { onSuccess: setCode },
    );
  const error = start.error ?? cancel.error;

  return (
    <Dialog open onClose={busy ? undefined : onClose} maxWidth="sm" fullWidth>
      <DialogTitle>{t("remotes:add.title")}</DialogTitle>
      <DialogContent>
        <Stack spacing={2}>
          {code ? (
            <PairingCode code={code} />
          ) : (
            <>
              <Alert severity="info">{t("remotes:add.longfredHint")}</Alert>
              {protocols.length > 1 && (
                <Tabs
                  value={protocol}
                  onChange={(_e, value: RemoteProtocol) => setProtocol(value)}
                  variant="fullWidth"
                >
                  {protocols.map((p) => (
                    <Tab key={p} value={p} label={t(`remotes:protocol.${p}` as const)} disabled={busy} />
                  ))}
                </Tabs>
              )}
              <VehicleScopeFields
                layoutId={layoutId}
                value={scope}
                onChange={setScope}
                disabled={busy}
              />
              <TextField
                type="number"
                label={t("remotes:fields.handsetBrakeSecs")}
                helperText={t("remotes:fields.handsetBrakeSecsHint", {
                  min: REMOTE_HANDSET_BRAKE_SECS_MIN,
                  max: REMOTE_HANDSET_BRAKE_SECS_MAX,
                })}
                value={brakeSecs}
                error={!brakeValid}
                onChange={(e) => setBrakeSecs(e.target.value)}
                disabled={busy}
                fullWidth
              />
              <Typography variant="body2" color="text.secondary">
                {t("remotes:add.unpairFirst")}
              </Typography>
            </>
          )}
          {error != null && <Alert severity="error">{errorText(error)}</Alert>}
        </Stack>
      </DialogContent>
      <DialogActions>
        {code ? (
          <>
            <Button
              color="error"
              onClick={() => cancel.mutate(undefined, { onSuccess: onClose })}
              disabled={busy}
            >
              {t("remotes:actions.cancelPairing")}
            </Button>
            <Button onClick={onClose}>{t("common:actions.close")}</Button>
          </>
        ) : (
          <>
            <Button onClick={onClose} disabled={busy}>
              {t("common:actions.cancel")}
            </Button>
            <Button
              variant="contained"
              onClick={create}
              disabled={busy || !isScopeValid(scope) || !brakeValid}
            >
              {t("remotes:actions.generatePairing")}
            </Button>
          </>
        )}
      </DialogActions>
    </Dialog>
  );
}

function PairingCode({ code }: { code: RemotePendingPairing }) {
  const { t } = useTranslation("remotes");
  const now = useNow(1000);
  const seconds = Math.max(0, Math.floor((code.expiresAt - now) / 1000));
  const isZ21 = code.protocol === REMOTE_PROTOCOL_Z21;
  return (
    <>
      <Typography
        variant="h4"
        component="p"
        sx={{ whiteSpace: "pre-line", fontFamily: "monospace" }}
      >
        {isZ21 && code.pairingCV3 != null && code.pairingCV4 != null
          ? formatZ21PairingCodeLines(code.pairingCV3, code.pairingCV4, t("pending.z21.or"))
          : code.displayLabel}
      </Typography>
      <Typography variant="body2" sx={{ whiteSpace: "pre-line" }}>
        {t(isZ21 ? "protocolPending.z21.instructions" : "protocolPending.withrottle.instructions")}
      </Typography>
      <Alert severity={seconds > 0 ? "info" : "warning"}>
        {seconds > 0 ? t("pending.expires", { seconds }) : t("pending.expired")}
      </Alert>
    </>
  );
}
