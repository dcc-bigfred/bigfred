import { Chip, Tooltip, Typography, type ChipProps } from "@mui/material";
import BatteryChargingFullIcon from "@mui/icons-material/BatteryChargingFull";
import BatteryFullIcon from "@mui/icons-material/BatteryFull";
import BatteryAlertIcon from "@mui/icons-material/BatteryAlert";
import NetworkPingIcon from "@mui/icons-material/NetworkPing";
import WifiIcon from "@mui/icons-material/Wifi";
import { useTranslation } from "react-i18next";

import type { Handset } from "../../api/remotes";
import {
  batteryLevel,
  formatAge,
  isReportStale,
  pingState,
  signalLevel,
  type Level,
} from "../../utils/handsets";

const COLOR: Record<Level, ChipProps["color"]> = {
  good: "success",
  fair: "warning",
  poor: "error",
};

interface Props {
  handset: Handset;
  now: number;
}

function NoData() {
  return (
    <Typography component="span" variant="body2" color="text.secondary">
      —
    </Typography>
  );
}

export function OnlineChip({ handset }: { handset: Handset }) {
  const { t } = useTranslation("remotes");
  if (handset.idleBraked) {
    return <Chip size="small" color="warning" label={t("state.idleBraked")} />;
  }
  return handset.online ? (
    <Chip size="small" color="success" label={t("state.online")} />
  ) : (
    <Chip size="small" variant="outlined" label={t("state.offline")} />
  );
}

// ReportedChip shows a value from the last report and fades it when that is old.
function ReportedChip({ handset, now, ...chip }: Props & ChipProps) {
  const { t, i18n } = useTranslation("remotes");
  const stale = !handset.online || isReportStale(handset, now);
  return (
    <Tooltip
      title={t("report.age", {
        age: formatAge(handset.reportedAt ?? 0, now, i18n.language),
      })}
    >
      <Chip
        size="small"
        {...chip}
        color={stale ? "default" : chip.color}
        variant="outlined"
        sx={{ opacity: stale ? 0.6 : 1 }}
      />
    </Tooltip>
  );
}

export function BatteryChip({ handset, now }: Props) {
  const battery = handset.report?.battery;
  if (!battery) return <NoData />;
  const level = batteryLevel(battery.percent);
  const Icon = battery.usbPower
    ? BatteryChargingFullIcon
    : level === "poor"
      ? BatteryAlertIcon
      : BatteryFullIcon;
  return (
    <ReportedChip
      handset={handset}
      now={now}
      color={COLOR[level]}
      icon={<Icon />}
      label={`${battery.percent}%`}
    />
  );
}

export function SignalChip({ handset, now }: Props) {
  const rssi = handset.report?.network?.rssi;
  if (rssi == null) return <NoData />;
  return (
    <ReportedChip
      handset={handset}
      now={now}
      color={COLOR[signalLevel(rssi)]}
      icon={<WifiIcon />}
      label={`${rssi} dBm`}
    />
  );
}

export function PingChip({ handset }: { handset: Handset }) {
  const { t } = useTranslation("remotes");
  const ping = pingState(handset);
  if (ping.kind === "unknown") return <NoData />;
  return (
    <Chip
      size="small"
      variant="outlined"
      color={ping.kind === "ok" ? "default" : "error"}
      icon={<NetworkPingIcon />}
      label={ping.kind === "ok" ? `${ping.ms} ms` : t("ping.lost")}
    />
  );
}
