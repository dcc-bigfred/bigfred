import { Alert } from "@mui/material";
import { useTranslation } from "react-i18next";

import { useSocket } from "../../context/SocketContext";

/** Warns while the websocket is down and the list on the page does not update. */
export default function LiveStatus() {
  const { t } = useTranslation("remotes");
  const { connected } = useSocket();
  return connected ? null : <Alert severity="warning">{t("alerts.notLive")}</Alert>;
}
