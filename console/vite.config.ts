/// <reference types="vitest/config" />
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import floors from "../quality/coverage-floors.json" with { type: "json" };

// The API is reached by relative URLs on the console's own origin (D-69).
// In development the dev server forwards the public ConnectRPC paths and
// /media/rec playback streams to the local API, so the HttpOnly refresh
// cookie and same-origin audio behave exactly as behind the production proxy.
const apiTarget = "http://localhost:8080";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      "/atsapbx.v1.": { target: apiTarget, changeOrigin: false },
      "/media/rec": { target: apiTarget, changeOrigin: false },
    },
  },
  preview: {
    port: 4173,
    strictPort: true,
    proxy: {
      "/atsapbx.v1.": { target: apiTarget, changeOrigin: false },
      "/media/rec": { target: apiTarget, changeOrigin: false },
    },
  },
  build: {
    sourcemap: false,
    target: "es2023",
  },
  test: {
    environment: "jsdom",
    environmentOptions: { jsdom: { url: "http://localhost:3000/" } },
    setupFiles: ["src/test/setup.ts"],
    // e2e/support holds the browser fixture's pure parts and the guard that
    // every browser spec uses it (console-a11y-scan).
    include: ["src/**/*.test.{ts,tsx}", "e2e/support/**/*.test.ts"],
    restoreMocks: true,
    // Typing whole forms with user-event under coverage is slow on a busy
    // machine; 5 s made the gate flaky. 20 s still catches a real hang.
    testTimeout: 20_000,
    // The contrast gate reads the real token file (src/styles/
    // contrast.test.ts); Vitest otherwise empties CSS imports.
    css: { include: [/tokens\.css/] },
    // Coverage (quality-and-supply-chain-gates, D-71). Thresholds are the
    // floors in quality/coverage-floors.json: measured once, then only
    // ever raised. Generated clients and test helpers are not ours to
    // cover; the entry point is proven by the browser tiers, and so is the
    // SIP.js adapter (client.ts). client.ts is excluded to keep the measured
    // scope unchanged: v8 counts only files a test loads, and it entered the
    // count only because its sendDigits unit test now loads it.
    coverage: {
      provider: "v8",
      include: ["src/**/*.{ts,tsx}"],
      exclude: ["src/api/gen/**", "src/test/**", "src/**/*.test.{ts,tsx}", "src/main.tsx", "src/features/softphone/client.ts", "src/vite-env.d.ts"],
      reporter: ["text-summary", "json-summary", "lcov", "cobertura"],
      reportsDirectory: "coverage",
      thresholds: floors.console,
    },
  },
});
