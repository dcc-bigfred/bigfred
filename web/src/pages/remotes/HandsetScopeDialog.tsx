import { useState } from "react";
import { Alert, Button, Dialog, DialogActions, DialogContent, DialogTitle } from "@mui/material";
import { useTranslation } from "react-i18next";

import { useUpdateRemoteScope, type Handset, type RemoteScope } from "../../api/remotes";
import { useApiErrorText } from "../../hooks/useApiErrorText";
import VehicleScopeFields, { isScopeValid } from "./VehicleScopeFields";

interface Props {
  layoutId: number;
  handset: Handset;
  label: string;
  onClose: () => void;
}

/** Changes the vehicles of a paired handset. */
export default function HandsetScopeDialog({ layoutId, handset, label, onClose }: Props) {
  const { t } = useTranslation(["remotes", "common"]);
  const errorText = useApiErrorText();
  const update = useUpdateRemoteScope(layoutId, handset.commandStationId);
  const [scope, setScope] = useState<RemoteScope>({
    allowAllVehicles: handset.allowAllVehicles,
    vehicleIds: handset.allowedVehicles.map((v) => v.vehicleId),
  });

  const save = () =>
    update.mutate({ ...scope, clientKey: handset.clientKey }, { onSuccess: onClose });

  return (
    <Dialog open onClose={update.isPending ? undefined : onClose} maxWidth="sm" fullWidth>
      <DialogTitle>{t("remotes:scope.title", { name: label })}</DialogTitle>
      <DialogContent>
        <VehicleScopeFields
          layoutId={layoutId}
          value={scope}
          onChange={setScope}
          disabled={update.isPending}
        />
        {update.isError && (
          <Alert severity="error" sx={{ mt: 2 }}>
            {errorText(update.error)}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} disabled={update.isPending}>
          {t("common:actions.cancel")}
        </Button>
        <Button
          variant="contained"
          onClick={save}
          disabled={update.isPending || !isScopeValid(scope)}
        >
          {t("common:actions.save")}
        </Button>
      </DialogActions>
    </Dialog>
  );
}
