import { useState } from "react";
import {
  Accordion,
  AccordionDetails,
  AccordionSummary,
  Box,
  Button,
  Stack,
  Typography,
} from "@mui/material";
import ExpandMoreIcon from "@mui/icons-material/ExpandMore";
import { useTranslation } from "react-i18next";

import { useUnpairRemote, type Handset } from "../../api/remotes";
import { BatteryChip, OnlineChip, SignalChip } from "../../components/handsets/HandsetChips";
import HandsetDetails from "../../components/handsets/HandsetDetails";
import UnpairHandsetDialog from "../../components/handsets/UnpairHandsetDialog";
import { useNow } from "../../hooks/useNow";
import { formatAge, handsetLabel } from "../../utils/handsets";
import HandsetScopeDialog from "./HandsetScopeDialog";

interface Props {
  layoutId: number;
  csId: number;
  handsets: Handset[];
}

/** The user's own handsets on one command station. */
export default function HandsetList({ layoutId, csId, handsets }: Props) {
  const { t, i18n } = useTranslation("remotes");
  const now = useNow(10_000);
  const unpair = useUnpairRemote(layoutId, csId);
  const [open, setOpen] = useState<{ dialog: "scope" | "unpair"; clientKey: string } | null>(null);
  // The handset may vanish from the list while a dialog about it is open.
  const target = handsets.find((h) => h.clientKey === open?.clientKey);
  const close = () => {
    setOpen(null);
    unpair.reset();
  };

  if (handsets.length === 0) {
    return (
      <Typography variant="body2" color="text.secondary">
        {t("list.empty")}
      </Typography>
    );
  }

  return (
    <Box>
      {handsets.map((h) => (
        <Accordion key={h.clientKey} variant="outlined" disableGutters>
          <AccordionSummary expandIcon={<ExpandMoreIcon />}>
            <Stack sx={{ width: "100%", pr: 1 }} spacing={1}>
              <Stack direction="row" spacing={1} alignItems="center" justifyContent="space-between">
                <Typography fontWeight={600} sx={{ overflowWrap: "anywhere" }}>
                  {handsetLabel(h, handsets)}
                </Typography>
                <OnlineChip handset={h} />
              </Stack>
              <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
                {h.report?.battery && <BatteryChip handset={h} now={now} />}
                {h.report?.network?.rssi != null && <SignalChip handset={h} now={now} />}
                <Typography variant="body2" color="text.secondary">
                  {[
                    h.ip,
                    h.online
                      ? null
                      : t("list.lastSeen", { age: formatAge(h.lastSeenAt, now, i18n.language) }),
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                </Typography>
              </Stack>
            </Stack>
          </AccordionSummary>
          <AccordionDetails>
            <Stack spacing={2}>
              <Typography variant="body2">
                {h.allowAllVehicles
                  ? t("fields.allowAllVehicles")
                  : t("list.vehicles", {
                      addresses: h.allowedVehicles.map((v) => v.addr).join(", ") || "—",
                    })}
              </Typography>
              <HandsetDetails handset={h} />
              <Stack direction="row" spacing={1}>
                <Button
                  variant="outlined"
                  onClick={() => setOpen({ dialog: "scope", clientKey: h.clientKey })}
                >
                  {t("actions.editScope")}
                </Button>
                <Button
                  variant="outlined"
                  color="error"
                  onClick={() => setOpen({ dialog: "unpair", clientKey: h.clientKey })}
                >
                  {t("actions.unpair")}
                </Button>
              </Stack>
            </Stack>
          </AccordionDetails>
        </Accordion>
      ))}

      {target && open?.dialog === "scope" && (
        <HandsetScopeDialog
          layoutId={layoutId}
          handset={target}
          label={handsetLabel(target, handsets)}
          onClose={close}
        />
      )}
      {target && open?.dialog === "unpair" && (
        <UnpairHandsetDialog
          handset={target}
          label={handsetLabel(target, handsets)}
          onUnpair={() => unpair.mutateAsync(target.clientKey)}
          pending={unpair.isPending}
          error={unpair.error}
          onClose={close}
        />
      )}
    </Box>
  );
}
