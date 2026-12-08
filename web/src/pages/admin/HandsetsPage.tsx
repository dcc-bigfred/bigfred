import { Fragment, useMemo, useState } from "react";
import {
  Alert,
  Box,
  Button,
  Chip,
  CircularProgress,
  Collapse,
  Container,
  IconButton,
  Paper,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  TableSortLabel,
  TextField,
  Typography,
} from "@mui/material";
import ExpandLessIcon from "@mui/icons-material/ExpandLess";
import ExpandMoreIcon from "@mui/icons-material/ExpandMore";
import { useTranslation } from "react-i18next";

import { useMe } from "../../api/auth";
import { useLayoutCommandStations } from "../../api/command_stations";
import { useLayoutHandsets, useUnpairAnyHandset, type Handset } from "../../api/remotes";
import {
  BatteryChip,
  OnlineChip,
  PingChip,
  SignalChip,
} from "../../components/handsets/HandsetChips";
import HandsetDetails from "../../components/handsets/HandsetDetails";
import LiveStatus from "../../components/handsets/LiveStatus";
import UnpairHandsetDialog from "../../components/handsets/UnpairHandsetDialog";
import { useApiErrorText } from "../../hooks/useApiErrorText";
import { useNow } from "../../hooks/useNow";
import { formatAge, handsetLabel } from "../../utils/handsets";

// The same client may be connected to two command stations.
const rowKey = (h: Handset) => `${h.commandStationId}/${h.clientKey}`;

const COLUMNS = [
  "owner",
  "handset",
  "station",
  "state",
  "signal",
  "battery",
  "ping",
  "ip",
  "lastSeen",
] as const;
type Column = (typeof COLUMNS)[number];

// HandsetsPage shows admins every handset of the layout: whose it is, how well it
// is connected and how full its battery is. It updates over the websocket.
export default function HandsetsPage() {
  const { t, i18n } = useTranslation("remotes");
  const errorText = useApiErrorText();
  const layoutId = useMe().data?.layoutId ?? null;
  const stations = useLayoutCommandStations(layoutId);
  const list = useLayoutHandsets(layoutId);
  const unpair = useUnpairAnyHandset(layoutId ?? 0);
  const now = useNow(10_000);

  const [filter, setFilter] = useState("");
  const [sort, setSort] = useState<{ by: Column; desc: boolean }>({ by: "owner", desc: false });
  const [expanded, setExpanded] = useState<string | null>(null);
  const [unpairing, setUnpairing] = useState<string | null>(null);

  const all = useMemo(() => list.data ?? [], [list.data]);
  const stationName = useMemo(() => {
    const names = new Map((stations.data ?? []).map((s) => [s.id, s.name]));
    return (h: Handset) => names.get(h.commandStationId) ?? `#${h.commandStationId}`;
  }, [stations.data]);

  const rows = useMemo(() => {
    // Handsets without a value come last in both directions.
    const value = (h: Handset): string | number | undefined => {
      switch (sort.by) {
        case "owner":
          return h.userLogin?.toLowerCase();
        case "handset":
          return handsetLabel(h, all).toLowerCase();
        case "station":
          return stationName(h).toLowerCase();
        case "state":
          return h.online ? 0 : 1;
        case "signal":
          return h.report?.network?.rssi;
        case "battery":
          return h.report?.battery?.percent;
        case "ping":
          return h.ping?.rttUs;
        case "ip":
          return h.ip;
        case "lastSeen":
          return h.lastSeenAt;
      }
    };
    const needle = filter.trim().toLowerCase();
    return all
      .filter((h) =>
        [h.userLogin, handsetLabel(h, all), h.hostname, h.ip, h.uuid, stationName(h)].some((text) =>
          text?.toLowerCase().includes(needle),
        ),
      )
      .sort((a, b) => {
        const x = value(a);
        const y = value(b);
        if (x == null || y == null) return x == null ? (y == null ? 0 : 1) : -1;
        const order = x < y ? -1 : x > y ? 1 : rowKey(a).localeCompare(rowKey(b));
        return sort.desc ? -order : order;
      });
  }, [all, filter, sort, stationName]);

  const target = all.find((h) => rowKey(h) === unpairing);
  const closeUnpair = () => {
    setUnpairing(null);
    unpair.reset();
  };

  return (
    <Container maxWidth="xl" sx={{ py: { xs: 3, sm: 5 } }}>
      <Stack spacing={3}>
        <Box>
          <Typography variant="h4" component="h1" gutterBottom>
            {t("admin.title")}
          </Typography>
          <Typography variant="body2" color="text.secondary">
            {t("admin.subtitle")}
          </Typography>
        </Box>

        <LiveStatus />
        {list.isError && <Alert severity="error">{errorText(list.error)}</Alert>}

        <TextField
          size="small"
          label={t("admin.filter")}
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          sx={{ maxWidth: 360 }}
        />

        <Paper variant="outlined">
          {list.isLoading ? (
            <Box sx={{ p: 4, display: "flex", justifyContent: "center" }}>
              <CircularProgress />
            </Box>
          ) : rows.length === 0 ? (
            <Typography variant="body2" color="text.secondary" sx={{ p: 4 }}>
              {t(all.length === 0 ? "admin.empty" : "admin.noMatch")}
            </Typography>
          ) : (
            <TableContainer>
              <Table size="small">
                <TableHead>
                  <TableRow>
                    {COLUMNS.map((c) => (
                      <TableCell key={c} sortDirection={sort.by === c && (sort.desc ? "desc" : "asc")}>
                        <TableSortLabel
                          active={sort.by === c}
                          direction={sort.by === c && sort.desc ? "desc" : "asc"}
                          onClick={() => setSort({ by: c, desc: sort.by === c && !sort.desc })}
                        >
                          {t(`admin.columns.${c}` as const)}
                        </TableSortLabel>
                      </TableCell>
                    ))}
                    <TableCell />
                  </TableRow>
                </TableHead>
                <TableBody>
                  {rows.map((h) => {
                    const key = rowKey(h);
                    const open = expanded === key;
                    return (
                      <Fragment key={key}>
                        <TableRow hover sx={{ "& > *": { borderBottom: open ? 0 : undefined } }}>
                          <TableCell>
                            {h.paired ? (
                              h.userLogin
                            ) : (
                              <Chip size="small" variant="outlined" label={t("state.unpaired")} />
                            )}
                          </TableCell>
                          <TableCell>{handsetLabel(h, all)}</TableCell>
                          <TableCell>{stationName(h)}</TableCell>
                          <TableCell>
                            <OnlineChip handset={h} />
                          </TableCell>
                          <TableCell>
                            <SignalChip handset={h} now={now} />
                          </TableCell>
                          <TableCell>
                            <BatteryChip handset={h} now={now} />
                          </TableCell>
                          <TableCell>
                            <PingChip handset={h} />
                          </TableCell>
                          <TableCell>{h.ip ?? "—"}</TableCell>
                          <TableCell>
                            {h.online ? t("admin.now") : formatAge(h.lastSeenAt, now, i18n.language)}
                          </TableCell>
                          <TableCell align="right" sx={{ whiteSpace: "nowrap" }}>
                            {h.paired && (
                              <Button size="small" color="error" onClick={() => setUnpairing(key)}>
                                {t("actions.disconnect")}
                              </Button>
                            )}
                            <IconButton
                              size="small"
                              aria-label={t("admin.details")}
                              aria-expanded={open}
                              onClick={() => setExpanded(open ? null : key)}
                            >
                              {open ? <ExpandLessIcon /> : <ExpandMoreIcon />}
                            </IconButton>
                          </TableCell>
                        </TableRow>
                        <TableRow>
                          <TableCell colSpan={COLUMNS.length + 1} sx={{ py: 0, borderBottom: open ? undefined : 0 }}>
                            <Collapse in={open} unmountOnExit>
                              <Box sx={{ py: 2 }}>
                                <HandsetDetails handset={h} />
                              </Box>
                            </Collapse>
                          </TableCell>
                        </TableRow>
                      </Fragment>
                    );
                  })}
                </TableBody>
              </Table>
            </TableContainer>
          )}
        </Paper>
      </Stack>

      {target && (
        <UnpairHandsetDialog
          forAdmin
          handset={target}
          label={handsetLabel(target, all)}
          onUnpair={() => unpair.mutateAsync(target)}
          pending={unpair.isPending}
          error={unpair.error}
          onClose={closeUnpair}
        />
      )}
    </Container>
  );
}
