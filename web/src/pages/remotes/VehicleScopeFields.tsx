import { useMemo } from "react";
import { Autocomplete, FormControlLabel, Stack, Switch, TextField } from "@mui/material";
import { useTranslation } from "react-i18next";

import type { RemoteScope } from "../../api/remotes";
import { useLayoutVehicles } from "../../api/vehicles";

interface Props {
  layoutId: number;
  value: RemoteScope;
  onChange: (scope: RemoteScope) => void;
  disabled: boolean;
}

export function isScopeValid(scope: RemoteScope): boolean {
  return scope.allowAllVehicles || scope.vehicleIds.length > 0;
}

/** Which vehicles a handset may drive. */
export default function VehicleScopeFields({ layoutId, value, onChange, disabled }: Props) {
  const { t } = useTranslation("remotes");
  const roster = useLayoutVehicles(layoutId);
  const drivable = useMemo(
    () => (roster.data ?? []).filter((v) => v.canDrive !== false && v.dccAddress != null),
    [roster.data],
  );

  return (
    <Stack spacing={1}>
      <FormControlLabel
        control={
          <Switch
            checked={value.allowAllVehicles}
            onChange={(e) => onChange({ allowAllVehicles: e.target.checked, vehicleIds: [] })}
            disabled={disabled}
          />
        }
        label={t("fields.allowAllVehicles")}
      />
      {!value.allowAllVehicles && (
        <Autocomplete
          multiple
          options={drivable}
          value={drivable.filter((v) => value.vehicleIds.includes(v.id))}
          onChange={(_e, picked) =>
            onChange({ allowAllVehicles: false, vehicleIds: picked.map((v) => v.id) })
          }
          getOptionLabel={(v) => `${v.name} (${v.dccAddress})`}
          isOptionEqualToValue={(a, b) => a.id === b.id}
          renderInput={(params) => (
            <TextField
              {...params}
              label={t("fields.vehicles")}
              placeholder={t("fields.vehiclesPlaceholder")}
            />
          )}
          disabled={disabled}
        />
      )}
    </Stack>
  );
}
