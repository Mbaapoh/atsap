import type { Page } from "@playwright/test";
import { mockSession } from "./support/session";
import { mockSip, SIP_URL } from "./support/sip";
import { expect, expectAccessible, test } from "./support/test";

// softphone-call-presence: the browser phone in a real browser, against a
// mocked SIP registrar and far end (support/sip.ts). The rig spec
// (browser-phone.rig.spec.ts) proves the same against the engine.

test.use({
  permissions: ["microphone"],
  launchOptions: { args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream"] },
});

const webrtc1001 = {
  extensionId: "e-1001",
  number: "1001",
  displayName: "Reception",
  deviceType: "DEVICE_TYPE_WEBRTC",
  authUsername: "e_1001",
  registration: "REGISTRATION_STATUS_REGISTERED",
};

async function mockPhoneApi(page: Page): Promise<void> {
  await mockSession(page);
  await page.route("**/atsapbx.v1.PbxService/ListExtensions", (r) => r.fulfill({ contentType: "application/json", body: JSON.stringify({ extensions: [webrtc1001] }) }));
  await page.route("**/atsapbx.v1.PbxService/GetSipRegistrar", (r) =>
    r.fulfill({ contentType: "application/json", body: JSON.stringify({ configured: true, host: "sip.e2e.test", port: 5060, transport: "udp", webrtcUrl: SIP_URL, iceServers: [] }) }),
  );
}

// callFromPhonePage registers 1001 and calls 1002, which answers.
async function callFromPhonePage(page: Page): Promise<void> {
  await page.goto("/phone");
  const select = page.getByLabel("WEBRTC extension");
  await expect(select.locator("option", { hasText: "1001" })).toHaveCount(1);
  await page.getByLabel("SIP password").fill("secret");
  await page.getByRole("button", { name: "Connect" }).click();
  await expect(page.getByText("Registered as 1001")).toBeVisible();
  await page.getByLabel("Number to call").fill("1002");
  await page.getByRole("button", { name: "Call", exact: true }).click();
  await expect(page.getByText("In call with 1002")).toBeVisible();
}

const region = (page: Page) => page.getByRole("region", { name: "Browser phone call" });

test("in-call region on another page: who, a running duration, and Hang up by keyboard", async ({ page }) => {
  await mockPhoneApi(page);
  const sip = await mockSip(page);
  await callFromPhonePage(page);
  // The phone page has its own controls: no region there.
  await expect(region(page)).toHaveCount(0);

  // Navigating inside the console keeps the call (a reload would end it).
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Users" }).click();
  const heading = page.getByRole("heading", { level: 1, name: "Users" });
  await expect(heading).toBeFocused();
  await expect(region(page)).toBeVisible();
  await expect(region(page)).toContainText("In call with 1002");
  await expect(region(page).getByRole("link", { name: "Return to call" })).toHaveAttribute("href", "/phone");
  // The clock runs.
  await expect(region(page).locator("time")).not.toHaveText("0:00", { timeout: 3_000 });
  // The region did not take focus from the page heading.
  await expect(heading).toBeFocused();
  await expectAccessible(page, "the in-call region on the Users page");

  // Hang up by keyboard: the far end receives the BYE and the region goes.
  await region(page).getByRole("button", { name: "Hang up" }).focus();
  await page.keyboard.press("Enter");
  await expect(region(page)).toHaveCount(0);
  await expect.poll(() => sip.requests).toContain("BYE");
  // The top-bar entry no longer says in call.
  await expect(page.getByRole("link", { name: "Phone 1001" })).toBeVisible();
});

test("Return to call goes back to the phone page and its controls", async ({ page }) => {
  await mockPhoneApi(page);
  await mockSip(page);
  await callFromPhonePage(page);
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Call history" }).click();
  await expect(region(page)).toBeVisible();

  await region(page).getByRole("link", { name: "Return to call" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Browser phone" })).toBeVisible();
  await expect(region(page)).toHaveCount(0);
  await expect(page.getByText("In call with 1002")).toBeVisible();
  await expect(page.getByRole("button", { name: "Hang up" })).toBeVisible();
});

test.describe("phone width", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("the in-call region fits the screen without sideways scrolling", async ({ page }) => {
    await mockPhoneApi(page);
    await mockSip(page);
    await callFromPhonePage(page);
    await page.getByRole("button", { name: "Open navigation" }).click();
    await page.getByRole("dialog").getByRole("link", { name: "Users" }).click();
    await expect(region(page)).toBeVisible();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    expect(overflow).toBeLessThanOrEqual(0);
    for (const target of [region(page).getByRole("link", { name: "Return to call" }), region(page).getByRole("button", { name: "Hang up" })]) {
      const box = await target.boundingBox();
      expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
    }
  });
});

test("closing the page during a call sends the far end a BYE", async ({ page }) => {
  await mockPhoneApi(page);
  const sip = await mockSip(page);
  await callFromPhonePage(page);
  expect(sip.requests).not.toContain("BYE");
  await page.close({ runBeforeUnload: true });
  await expect.poll(() => sip.requests).toContain("BYE");
});

test("keypad: a press and a typed key each send one DTMF digit; the page has no accessibility violation", async ({ page }) => {
  await mockPhoneApi(page);
  await mockSip(page);
  // The keypad's digits go out through the call's RTCDTMFSender (RFC 4733);
  // media never flows in this harness, so the browser's insertDTMF is the
  // observable wire.
  await page.addInitScript(() => {
    const sent: string[] = [];
    (window as unknown as { e2eDtmf: string[] }).e2eDtmf = sent;
    RTCDTMFSender.prototype.insertDTMF = function (tones: string) {
      sent.push(tones);
    };
  });
  await page.goto("/phone");
  await expect(page.getByRole("group", { name: "Keypad" })).toHaveCount(0);
  await callFromPhonePage(page);

  const keypad = page.getByRole("group", { name: "Keypad" });
  await expect(keypad.getByRole("button")).toHaveCount(12);
  await keypad.getByRole("button", { name: "5" }).click();
  await keypad.getByRole("button", { name: "7" }).focus();
  await page.keyboard.press("#");
  await expect(keypad).toHaveAccessibleDescription(/5#/);
  expect(await page.evaluate(() => (window as unknown as { e2eDtmf: string[] }).e2eDtmf)).toEqual(["5", "#"]);
  await expectAccessible(page, "the phone page with the keypad");

  await page.getByRole("button", { name: "Hang up" }).click();
  await expect(page.getByRole("group", { name: "Keypad" })).toHaveCount(0);
});

test("mute ringtone: a checkbox remembered across a reload; the page has no accessibility violation", async ({ page }) => {
  await mockPhoneApi(page);
  await mockSip(page);
  await page.goto("/phone");
  await page.getByLabel("SIP password").fill("secret");
  await page.getByRole("button", { name: "Connect" }).click();
  await expect(page.getByText("Registered as 1001")).toBeVisible();
  const box = page.getByRole("checkbox", { name: "Mute ringtone" });
  await expect(box).not.toBeChecked();
  await box.check();
  await expectAccessible(page, "the phone page with Mute ringtone");

  await page.reload();
  await page.getByLabel("SIP password").fill("secret");
  await page.getByRole("button", { name: "Connect" }).click();
  await expect(page.getByRole("checkbox", { name: "Mute ringtone" })).toBeChecked();
  await page.getByRole("checkbox", { name: "Mute ringtone" }).uncheck();
  await page.reload();
  await page.getByLabel("SIP password").fill("secret");
  await page.getByRole("button", { name: "Connect" }).click();
  await expect(page.getByRole("checkbox", { name: "Mute ringtone" })).not.toBeChecked();
});
