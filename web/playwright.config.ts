import { defineConfig, devices } from "@playwright/test";

const port = Number(process.env.E2E_PORT ?? 18090);
export const ADMIN_TOKEN = "e2e-admin-token-0123456789";

/**
 * End-to-end tests run the real Go server (in-memory store) serving the
 * built dashboard: `go build -o bin/ffserver ./cmd/ffserver && npm run build`
 * first.
 */
export default defineConfig({
  testDir: "e2e",
  timeout: 30_000,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: { baseURL: `http://localhost:${port}`, trace: "off", ...devices["Desktop Chrome"] },
  webServer: {
    command: "../bin/ffserver",
    url: `http://localhost:${port}/readyz`,
    reuseExistingServer: false,
    timeout: 20_000,
    env: {
      FFS_ADDR: `:${port}`,
      FFS_ADMIN_TOKENS: `e2e:${ADMIN_TOKEN}`,
      FFS_STATIC_DIR: "dist",
      FFS_SEED_DEMO: "true",
      FFS_SSE_HEARTBEAT: "2s",
      FFS_USAGE_FLUSH_INTERVAL: "200ms",
    },
  },
});
