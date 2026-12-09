import {
  Alert,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogContentText,
  DialogTitle,
} from "@mui/material";
import { useTranslation } from "react-i18next";

import type { Handset } from "../../api/remotes";
import { useApiErrorText } from "../../hooks/useApiErrorText";

interface Props {
  handset: Handset;
  label: string;
  /** Adds how to keep the owner out for good. */
  forAdmin?: boolean;
  onUnpair: () => Promise<unknown>;
  pending: boolean;
  error: unknown;
  onClose: () => void;
}

/** Asks before a handset is unpaired and says what will happen. */
export default function UnpairHandsetDialog(props: Props) {
  const { handset, label, forAdmin = false, onUnpair, pending, error, onClose } = props;
  const { t } = useTranslation(["remotes", "common"]);
  const errorText = useApiErrorText();

  const confirm = async () => {
    try {
      await onUnpair();
      onClose();
    } catch {
      // Shown below through `error`.
    }
  };

  return (
    <Dialog open onClose={pending ? undefined : onClose} maxWidth="xs" fullWidth>
      <DialogTitle>{t("remotes:unpair.title", { name: label })}</DialogTitle>
      <DialogContent>
        <DialogContentText>{t("remotes:unpair.locosStop")}</DialogContentText>
        <DialogContentText sx={{ mt: 1 }}>
          {t(handset.uuid ? "remotes:unpair.mayReturn" : "remotes:unpair.needsCode")}
        </DialogContentText>
        {forAdmin && (
          <DialogContentText sx={{ mt: 1 }}>{t("remotes:unpair.blockHint")}</DialogContentText>
        )}
        {error != null && (
          <Alert severity="error" sx={{ mt: 2 }}>
            {errorText(error)}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} disabled={pending}>
          {t("common:actions.cancel")}
        </Button>
        <Button color="error" variant="contained" onClick={confirm} disabled={pending}>
          {t("remotes:actions.unpair")}
        </Button>
      </DialogActions>
    </Dialog>
  );
}
