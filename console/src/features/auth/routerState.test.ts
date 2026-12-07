import { describe, expect, it } from "vitest";
import { isLocalPath, returnPath, stateString } from "./routerState";

describe("router state", () => {
  it.each([
    [{ from: "/calls?page=2" }, "/calls?page=2"],
    [{ from: "//evil.example/steal" }, "/"],
    [{ from: "https://evil.example" }, "/"],
    [{ from: 42 }, "/"],
    [null, "/"],
    ["/calls", "/"],
    [undefined, "/"],
  ])("returns %j to %s — a path on this site, or the overview", (state, want) => {
    expect(returnPath(state)).toBe(want);
  });

  // console-review-fixes 5.3 review: the URL parser treats "\" as "/" and
  // strips tab and newline, so "/\evil", "/\/evil" and "/<tab>/evil"
  // resolve off this site. Any backslash or control character is refused.
  it.each(["/\\evil.example", "/\\/evil.example", "/\t/evil.example"])("%j really does leave the site", (path) => {
    expect(new URL(path, "https://console.example").origin).not.toBe("https://console.example");
  });

  it.each([
    "/\\evil.example",
    "/\\/evil.example",
    "/\t/evil.example",
    "/\n/evil.example",
    "/reports\\x",
    "/reports\u0000",
    "/reports\u007f",
    "//evil.example",
    "https://evil.example",
    "reports",
    "",
  ])("refuses %j as a return path", (path) => {
    expect(isLocalPath(path)).toBe(false);
    expect(returnPath({ from: path })).toBe("/");
  });

  it.each(["/", "/reports?x=1", "/%2F%2Fevil", "/calls#top"])("allows %j, which stays on this site", (path) => {
    expect(isLocalPath(path)).toBe(true);
    expect(returnPath({ from: path })).toBe(path);
    expect(new URL(path, "https://console.example").origin).toBe("https://console.example");
  });

  it("reads a string field and nothing else", () => {
    expect(stateString({ blocked: "/calls" }, "blocked")).toBe("/calls");
    expect(stateString({ blocked: 1 }, "blocked")).toBeUndefined();
    expect(stateString({}, "blocked")).toBeUndefined();
    expect(stateString(null, "blocked")).toBeUndefined();
  });
});
