import { useMutation, useQuery, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { useEffect, useRef } from "react";

import { apiFetch } from "./client";
import { useSocket } from "../context/SocketContext";
import { replaceStation } from "../utils/handsets";

// Handset lists: REST gives the first state, then the websocket sends the whole
// list of a command station on every change. See docs/handsets.md.

export const REMOTE_PROTOCOL_Z21 = "z21" as const;
export const REMOTE_PROTOCOL_WITHROTTLE = "withrottle" as const;
export type RemoteProtocol =
  | typeof REMOTE_PROTOCOL_Z21
  | typeof REMOTE_PROTOCOL_WITHROTTLE;

export const REMOTE_HANDSET_BRAKE_SECS_DEFAULT = 6;
export const REMOTE_HANDSET_BRAKE_SECS_MIN = 6;
export const REMOTE_HANDSET_BRAKE_SECS_MAX = 60;

export interface RemoteVehicle {
  vehicleId: string;
  addr: number;
}

export interface HandsetBattery {
  percent: number;
  millivolts?: number;
  usbPower: boolean;
  charge?: "idle" | "pre" | "fast" | "done";
}

export type RoamingState = "unsupported" | "off" | "on";

export interface HandsetNetwork {
  ssid?: string;
  bssid?: string;
  channel?: number;
  rssi?: number;
  mac?: string;
  ip?: string;
  prefix?: number;
  gateway?: string;
  dns?: string;
  dhcp: boolean;
  roaming?: { r: RoamingState; k: RoamingState; v: RoamingState };
}

export interface HandsetReport {
  hostname?: string;
  name?: string;
  variant?: string;
  firmware?: string;
  battery?: HandsetBattery;
  network?: HandsetNetwork;
}

export interface Handset {
  clientKey: string;
  uuid?: string;
  commandStationId: number;
  protocol: string;
  paired: boolean;
  userId?: number;
  userLogin?: string;
  name?: string;
  hostname?: string;
  ip?: string;
  online: boolean;
  idleBraked: boolean;
  pairedAt?: number;
  byCode: boolean;
  lastSeenAt: number;
  expiresAt?: number;
  allowAllVehicles: boolean;
  allowedVehicles: RemoteVehicle[];
  handsetBrakeSecs?: number;
  report?: HandsetReport;
  reportedAt?: number;
  ping?: { rttUs?: number; at: number; lastReplyAt?: number };
}

export interface RemotePendingPairing {
  protocol: string;
  pairingCV3?: number;
  pairingCV4?: number;
  pairingCode?: string;
  displayLabel: string;
  createdAt: number;
  expiresAt: number;
  handsetBrakeSecs?: number;
}

export interface RemoteStatus {
  availableProtocols: { protocol: string; enabled: boolean }[];
  pendingPairing: RemotePendingPairing | null;
  handsets: Handset[];
}

export interface RemoteScope {
  vehicleIds: string[];
  allowAllVehicles: boolean;
}

function remoteStatusQueryKey(layoutId: number, csId: number) {
  return ["layouts", layoutId, "command-stations", csId, "remotes", "status"] as const;
}

function layoutHandsetsQueryKey(layoutId: number) {
  return ["layouts", layoutId, "remotes", "handsets"] as const;
}

function remotesBase(layoutId: number, csId: number) {
  return `/api/v1/layouts/${layoutId}/command-stations/${csId}/remotes`;
}

function byClient(path: string, clientKey: string) {
  return `${path}?clientKey=${encodeURIComponent(clientKey)}`;
}

// What changed while the websocket was down was not sent to us.
function useRefetchOnReconnect(queryKey: QueryKey) {
  const qc = useQueryClient();
  const { connected } = useSocket();
  const wasDown = useRef(false);
  const key = useRef(queryKey);
  key.current = queryKey;
  useEffect(() => {
    if (!connected) {
      wasDown.current = true;
    } else if (wasDown.current) {
      wasDown.current = false;
      void qc.invalidateQueries({ queryKey: key.current });
    }
  }, [connected, qc]);
}

/** The current user's handsets on one command station, live. */
export function useRemoteStatus(layoutId: number | null, csId: number | null) {
  const qc = useQueryClient();
  const { subscribe } = useSocket();
  const queryKey = remoteStatusQueryKey(layoutId ?? 0, csId ?? 0);
  const enabled = layoutId != null && layoutId > 0 && csId != null && csId > 0;

  const query = useQuery({
    queryKey,
    queryFn: () => apiFetch<RemoteStatus>(`${remotesBase(layoutId!, csId!)}/status`),
    enabled,
  });
  useRefetchOnReconnect(queryKey);

  useEffect(() => {
    if (!enabled) return;
    return subscribe("remote.myHandsetsChanged", (payload) => {
      const { commandStationId, handsets, pendingPairing } = payload as Pick<
        RemoteStatus,
        "handsets" | "pendingPairing"
      > & { commandStationId: number };
      if (commandStationId !== csId) return;
      qc.setQueryData<RemoteStatus>(remoteStatusQueryKey(layoutId!, csId!), (prev) =>
        prev ? { ...prev, handsets, pendingPairing } : prev,
      );
    });
  }, [enabled, layoutId, csId, subscribe, qc]);

  return query;
}

/** Every handset of the layout, live. Admins only. */
export function useLayoutHandsets(layoutId: number | null) {
  const qc = useQueryClient();
  const { subscribe } = useSocket();
  const queryKey = layoutHandsetsQueryKey(layoutId ?? 0);
  const enabled = layoutId != null && layoutId > 0;

  const query = useQuery({
    queryKey,
    queryFn: async () =>
      (await apiFetch<{ handsets: Handset[] }>(`/api/v1/layouts/${layoutId}/remotes/handsets`)).handsets,
    enabled,
  });
  useRefetchOnReconnect(queryKey);

  useEffect(() => {
    if (!enabled) return;
    return subscribe("remote.handsetsChanged", (payload) => {
      const { commandStationId, handsets } = payload as {
        commandStationId: number;
        handsets: Handset[];
      };
      qc.setQueryData<Handset[]>(layoutHandsetsQueryKey(layoutId!), (prev) =>
        prev ? replaceStation(prev, commandStationId, handsets) : prev,
      );
    });
  }, [enabled, layoutId, subscribe, qc]);

  return query;
}

// The websocket would bring the result of a mutation too, but up to half a second
// later; refetching keeps the page in step with the click.
function useRemoteMutation<Input, Output>(
  layoutId: number,
  csId: number,
  mutationFn: (input: Input) => Promise<Output>,
) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () =>
      qc.invalidateQueries({ queryKey: remoteStatusQueryKey(layoutId, csId) }),
  });
}

export function useStartRemotePairing(layoutId: number, csId: number) {
  return useRemoteMutation(
    layoutId,
    csId,
    ({ protocol, ...body }: RemoteScope & { protocol: RemoteProtocol; handsetBrakeSecs: number }) =>
      apiFetch<RemotePendingPairing>(`${remotesBase(layoutId, csId)}/${protocol}/pairing`, {
        method: "POST",
        body: JSON.stringify(body),
      }),
  );
}

export function useCancelRemotePairing(layoutId: number, csId: number) {
  return useRemoteMutation(layoutId, csId, (_: void) =>
    apiFetch<void>(`${remotesBase(layoutId, csId)}/pairing`, { method: "DELETE" }),
  );
}

export function useUpdateRemoteScope(layoutId: number, csId: number) {
  return useRemoteMutation(
    layoutId,
    csId,
    ({ clientKey, ...scope }: RemoteScope & { clientKey: string }) =>
      apiFetch<RemoteStatus>(byClient(`${remotesBase(layoutId, csId)}/session`, clientKey), {
        method: "PATCH",
        body: JSON.stringify(scope),
      }),
  );
}

/** Unpairs one of the user's own handsets. */
export function useUnpairRemote(layoutId: number, csId: number) {
  return useRemoteMutation(layoutId, csId, (clientKey: string) =>
    apiFetch<void>(byClient(`${remotesBase(layoutId, csId)}/session`, clientKey), {
      method: "DELETE",
    }),
  );
}

/** Unpairs any user's handset. Admins only. */
export function useUnpairAnyHandset(layoutId: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (h: Pick<Handset, "commandStationId" | "clientKey">) =>
      apiFetch<void>(byClient(`${remotesBase(layoutId, h.commandStationId)}/handsets`, h.clientKey), {
        method: "DELETE",
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: layoutHandsetsQueryKey(layoutId) }),
  });
}
