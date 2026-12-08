import { Box, Typography } from "@mui/material";
import { useTranslation } from "react-i18next";

import { REMOTE_PROTOCOL_WITHROTTLE, type Handset } from "../../api/remotes";

/** What is known about a handset beyond the columns of the lists. */
export default function HandsetDetails({ handset }: { handset: Handset }) {
  const { t, i18n } = useTranslation("remotes");
  const { report } = handset;
  const network = report?.network;
  const time = (ms?: number) => (ms ? new Date(ms).toLocaleString(i18n.language) : undefined);

  const rows: [string, string | undefined][] = [
    [
      t("details.protocol"),
      t(handset.protocol === REMOTE_PROTOCOL_WITHROTTLE ? "protocol.withrottle" : "protocol.z21"),
    ],
    ["UUID", handset.uuid],
    [t("details.clientKey"), handset.uuid ? undefined : handset.clientKey],
    [t("details.hostname"), handset.hostname],
    [t("details.firmware"), [report?.variant, report?.firmware].filter(Boolean).join(" ")],
    [
      t("details.charge"),
      report?.battery?.charge && t(`charge.${report.battery.charge}` as const),
    ],
    [t("details.ssid"), network?.ssid],
    [
      t("details.accessPoint"),
      network?.bssid &&
        (network.channel ? t("details.onChannel", { ap: network.bssid, channel: network.channel }) : network.bssid),
    ],
    [
      t("details.roaming"),
      network?.roaming &&
        (["r", "k", "v"] as const)
          .map((std) => `802.11${std}: ${t(`roaming.${network.roaming![std]}` as const)}`)
          .join(", "),
    ],
    [
      t("details.address"),
      network?.ip &&
        `${network.ip}/${network.prefix ?? ""} (${t(network.dhcp ? "details.dhcp" : "details.static")})`,
    ],
    [t("details.gateway"), network?.gateway],
    ["DNS", network?.dns],
    ["MAC", network?.mac],
    [t("details.pairedAt"), time(handset.pairedAt)],
    [t("details.expiresAt"), time(handset.expiresAt)],
    [
      t("details.brake"),
      handset.handsetBrakeSecs ? t("details.brakeSecs", { seconds: handset.handsetBrakeSecs }) : undefined,
    ],
  ];

  return (
    <Box
      component="dl"
      sx={{
        m: 0,
        display: "grid",
        gridTemplateColumns: { xs: "1fr", sm: "max-content 1fr" },
        columnGap: 3,
        rowGap: 0.5,
      }}
    >
      {rows
        .filter(([, value]) => value)
        .map(([label, value]) => (
          <Box key={label} sx={{ display: "contents" }}>
            <Typography component="dt" variant="body2" color="text.secondary">
              {label}
            </Typography>
            <Typography component="dd" variant="body2" sx={{ m: 0, overflowWrap: "anywhere" }}>
              {value}
            </Typography>
          </Box>
        ))}
    </Box>
  );
}
