import { describe, expect, it } from "vitest";
import { SignUpRefusalReason } from "../../api/gen/atsapbx/v1/auth_pb";
import { defaultSignUpSettings } from "../../api/mocks/signup";
import { fromForm, formProblem, toForm } from "./adapter";
import { retryText } from "./copy";
import { asSignUpError, SignUpRefusedError } from "./refusal";

// The sign-up feature's pure helpers (self-signup-google task 1.5).

describe("sign-up settings form", () => {
  const good = toForm({ ...defaultSignUpSettings, blockedDomains: ["spam.example"] });

  it("round-trips the lists one domain per line", () => {
    expect(good.blockedDomains).toBe("spam.example");
    const back = fromForm({ ...good, allowedDomains: " a.example ,\n\nb.example\n" });
    expect(back.allowedDomains).toEqual(["a.example", "b.example"]);
    expect(back.blockedDomains).toEqual(["spam.example"]);
  });

  it.each([
    [{ trialDays: 0 }, "Trial length must be 1 to 90 days."],
    [{ trialDays: 91 }, "Trial length must be 1 to 90 days."],
    [{ trialMaxExtensions: 51 }, "Trial extensions must be 1 to 50."],
    [{ trialMaxConcurrentCalls: 0 }, "Trial concurrent calls must be 1 to 20."],
    [{ globalTrialsPerDay: 0 }, "Every sign-up limit must be at least 1."],
    [{ perAddressBeginsPerHour: Number.NaN }, "Every sign-up limit must be at least 1."],
    [{ residencyZone: " " }, "Choose a residency zone."],
    [{ enabled: true, termsUrl: "https://x.example/t", termsVersion: "" }, "Add the terms URL and version before turning sign-up on."],
    [{ unblockedDomains: "com" }, '"com" is not a domain. Enter domains like example.com, one per line.'],
  ])("refuses %o", (change, message) => {
    expect(formProblem({ ...good, ...change })).toBe(message);
  });

  it("accepts a complete form", () => {
    expect(formProblem({ ...good, enabled: true, termsUrl: "https://x.example/t", termsVersion: "2026-12" })).toBeNull();
  });
});

describe("sign-up refusals", () => {
  it("adds the retry time and the operator contact", () => {
    expect(new SignUpRefusedError(SignUpRefusalReason.THROTTLED, 30).text).toBe("Too many sign-up attempts. Try again later. Try again in 1 minute.");
    expect(new SignUpRefusedError(SignUpRefusalReason.THROTTLED).text).toBe("Too many sign-up attempts. Try again later");
    expect(new SignUpRefusedError(SignUpRefusalReason.TRIAL_ENDED, 0, "sales@example.cm").text).toBe("Your trial has ended. Contact sales@example.cm.");
    expect(new SignUpRefusedError(SignUpRefusalReason.TRIAL_ENDED).text).toBe("Your trial has ended");
    expect(retryText(3600)).toBe("Try again in 60 minutes.");
  });

  it("treats an error with no refusal detail as an ordinary API error", () => {
    expect(asSignUpError(new Error("boom"))).not.toBeInstanceOf(SignUpRefusedError);
  });
});
