import { useCallback, useMemo, useState } from "react";
import {
  Alert,
  Box,
  Button,
  CircularProgress,
  Container,
  FormControl,
  InputLabel,
  MenuItem,
  Select,
  Stack,
  Typography,
} from "@mui/material";
import AddIcon from "@mui/icons-material/Add";
import { Link as RouterLink } from "react-router-dom";
import { useTranslation } from "react-i18next";

import { useMe } from "../../api/auth";
import { useLayoutCommandStations } from "../../api/command_stations";
import { useRemoteStatus, type RemoteProtocol } from "../../api/remotes";
import LiveStatus from "../../components/handsets/LiveStatus";
import { useApiErrorText } from "../../hooks/useApiErrorText";
import AddHandsetDialog from "./AddHandsetDialog";
import HandsetList from "./HandsetList";

// RemotesPage lists the current user's handsets on a command station and adds
// new ones. Admins see everybody's handsets on /admin/handsets.
export default function RemotesPage() {
  const { t } = useTranslation("remotes");
  const errorText = useApiErrorText();
  const layoutId = useMe().data?.layoutId ?? null;
  const stations = useLayoutCommandStations(layoutId);
  const withHandsets = useMemo(
    () => (stations.data ?? []).filter((s) => s.z21ServerEnabled || s.withrottleServerEnabled),
    [stations.data],
  );

  const [picked, setPicked] = useState<number | null>(null);
  const csId = withHandsets.some((s) => s.id === picked) ? picked : (withHandsets[0]?.id ?? null);
  const status = useRemoteStatus(layoutId, csId);
  const protocols = (status.data?.availableProtocols ?? [])
    .filter((p) => p.enabled)
    .map((p) => p.protocol as RemoteProtocol);

  const [adding, setAdding] = useState(false);
  const closeAdd = useCallback(() => setAdding(false), []);

  return (
    <Container maxWidth="md" sx={{ py: { xs: 3, sm: 5 } }}>
      <Stack spacing={3}>
        <Stack
          direction={{ xs: "column", sm: "row" }}
          alignItems={{ xs: "flex-start", sm: "center" }}
          justifyContent="space-between"
          spacing={2}
        >
          <Box>
            <Typography variant="h4" component="h1" gutterBottom>
              {t("title")}
            </Typography>
            <Typography variant="body2" color="text.secondary">
              {t("subtitle")}
            </Typography>
          </Box>
          <Button
            variant="contained"
            startIcon={<AddIcon />}
            onClick={() => setAdding(true)}
            disabled={protocols.length === 0}
          >
            {t(status.data?.pendingPairing ? "actions.showCode" : "actions.add")}
          </Button>
        </Stack>

        <LiveStatus />

        {!stations.isLoading && withHandsets.length === 0 && (
          <Alert severity="info">
            {t("alerts.noServer")}{" "}
            <Typography
              component={RouterLink}
              to="/admin/command-stations"
              variant="body2"
              sx={{ color: "inherit", fontWeight: 600 }}
            >
              {t("alerts.commandStationLink")}
            </Typography>
          </Alert>
        )}

        {withHandsets.length > 1 && (
          <FormControl fullWidth>
            <InputLabel>{t("fields.commandStation")}</InputLabel>
            <Select
              value={csId ?? ""}
              label={t("fields.commandStation")}
              onChange={(e) => setPicked(Number(e.target.value))}
            >
              {withHandsets.map((s) => (
                <MenuItem key={s.id} value={s.id}>
                  {s.name}
                </MenuItem>
              ))}
            </Select>
          </FormControl>
        )}

        {status.isLoading && (
          <Box sx={{ display: "flex", justifyContent: "center", py: 2 }}>
            <CircularProgress size={28} />
          </Box>
        )}
        {status.isError && <Alert severity="error">{errorText(status.error)}</Alert>}

        {layoutId != null && csId != null && status.data && (
          <>
            <HandsetList layoutId={layoutId} csId={csId} handsets={status.data.handsets} />
            {adding && protocols.length > 0 && (
              <AddHandsetDialog
                key={csId}
                layoutId={layoutId}
                csId={csId}
                status={status.data}
                protocols={protocols}
                onClose={closeAdd}
              />
            )}
          </>
        )}
      </Stack>
    </Container>
  );
}
