import { create } from "@bufbuild/protobuf";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, type ApiError } from "../../api/errors";
import { SignUpSettingsSchema, type SignUpSettings } from "../../api/gen/atsapbx/v1/identity_pb";

// The sign-up settings adapter (design D10): platform administrators
// read and replace the installation's self sign-up settings with an etag.

export interface SignUpSettingsForm {
  enabled: boolean;
  termsUrl: string;
  termsVersion: string;
  operatorContact: string;
  residencyZone: string;
  trialDays: number;
  trialMaxExtensions: number;
  trialMaxConcurrentCalls: number;
  allowedDomains: string;
  blockedDomains: string;
  unblockedDomains: string;
  perAddressBeginsPerHour: number;
  perAddressTrialsPerDay: number;
  globalTrialsPerHour: number;
  globalTrialsPerDay: number;
}

export interface LoadedSettings {
  form: SignUpSettingsForm;
  etag: string;
}

const lines = (list: string[]) => list.join("\n");
const unlines = (text: string) =>
  text
    .split(/[\n,]/)
    .map((d) => d.trim())
    .filter((d) => d !== "");

export function toForm(s: SignUpSettings): SignUpSettingsForm {
  return {
    enabled: s.enabled, termsUrl: s.termsUrl, termsVersion: s.termsVersion, operatorContact: s.operatorContact,
    residencyZone: s.residencyZone, trialDays: s.trialDays, trialMaxExtensions: s.trialMaxExtensions,
    trialMaxConcurrentCalls: s.trialMaxConcurrentCalls, allowedDomains: lines(s.allowedDomains),
    blockedDomains: lines(s.blockedDomains), unblockedDomains: lines(s.unblockedDomains),
    perAddressBeginsPerHour: s.perAddressBeginsPerHour, perAddressTrialsPerDay: s.perAddressTrialsPerDay,
    globalTrialsPerHour: s.globalTrialsPerHour, globalTrialsPerDay: s.globalTrialsPerDay,
  };
}

export function fromForm(f: SignUpSettingsForm): SignUpSettings {
  return create(SignUpSettingsSchema, {
    ...f,
    allowedDomains: unlines(f.allowedDomains),
    blockedDomains: unlines(f.blockedDomains),
    unblockedDomains: unlines(f.unblockedDomains),
  });
}

// formProblem is the first thing the server would refuse, in the
// console's words, so the administrator sees it before saving.
const between = (v: number, lo: number, hi: number) => Number.isInteger(v) && v >= lo && v <= hi;

export function formProblem(f: SignUpSettingsForm): string | null {
  if (!between(f.trialDays, 1, 90)) return "Trial length must be 1 to 90 days.";
  if (!between(f.trialMaxExtensions, 1, 50)) return "Trial extensions must be 1 to 50.";
  if (!between(f.trialMaxConcurrentCalls, 1, 20)) return "Trial concurrent calls must be 1 to 20.";
  for (const v of [f.perAddressBeginsPerHour, f.perAddressTrialsPerDay, f.globalTrialsPerHour, f.globalTrialsPerDay]) {
    if (!Number.isInteger(v) || v < 1) return "Every sign-up limit must be at least 1.";
  }
  if (f.residencyZone.trim() === "") return "Choose a residency zone.";
  if (f.enabled && (f.termsUrl.trim() === "" || f.termsVersion.trim() === "")) {
    return "Add the terms URL and version before turning sign-up on.";
  }
  for (const d of [...unlines(f.allowedDomains), ...unlines(f.blockedDomains), ...unlines(f.unblockedDomains)]) {
    if (!/^[a-z0-9-]+(\.[a-z0-9-]+)+$/i.test(d)) return `"${d}" is not a domain. Enter domains like example.com, one per line.`;
  }
  return null;
}

const settingsKey = ["signup", "settings"] as const;

export function useSignUpSettings() {
  const { identity } = useApiClients();
  return useQuery<LoadedSettings, ApiError>({
    queryKey: settingsKey,
    queryFn: () =>
      callApi(async () => {
        const res = await identity.getSignUpSettings({});
        return { form: toForm(res.settings ?? create(SignUpSettingsSchema)), etag: res.etag };
      }),
  });
}

// SaveOutcome is how a save ended: saved, or why not.
export type SaveOutcome = { ok: true; loaded: LoadedSettings } | { ok: false; stale: boolean; message: string };

export function useSaveSignUpSettings() {
  const { identity } = useApiClients();
  const queryClient = useQueryClient();
  return useMutation<SaveOutcome, never, LoadedSettings>({
    mutationFn: async ({ form, etag }) => {
      try {
        const res = await identity.updateSignUpSettings({ settings: fromForm(form), etag });
        const loaded = { form: toForm(res.settings ?? create(SignUpSettingsSchema)), etag: res.etag };
        queryClient.setQueryData(settingsKey, loaded);
        return { ok: true, loaded };
      } catch (err) {
        const d = errorDetail(err);
        if (d.aborted) return { ok: false, stale: true, message: "Someone else changed these settings. Reload to see them." };
        const message =
          d.kind === "invalid"
            ? "The server refused some values. Check them and try again."
            : d.kind === "forbidden"
              ? "Only a platform administrator can change sign-up."
              : "The settings were not saved. Try again.";
        return { ok: false, stale: false, message };
      }
    },
  });
}
