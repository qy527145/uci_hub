#!/usr/bin/env bun
// Dev mode: run the Gateway (Go) with the web assets already built, plus a
// Vite dev server with HMR that proxies /api and /uci_net to it.
//   bun run dev
import { $ } from "bun"

const GW_PORT = 11717
const VITE_PORT = 5173

const gateway = Bun.spawn(
  ["go", "run", "./cmd/uci_gateway", "--host", "127.0.0.1", "--port", String(GW_PORT), "--state", ".dev-state.json"],
  { stdout: "inherit", stderr: "inherit" },
)

// Give the Go process time to bind before Vite starts proxying.
await Bun.sleep(700)

const vite = Bun.spawn(["bunx", "vite", "--port", String(VITE_PORT), "--host", "127.0.0.1"], {
  cwd: "web",
  stdout: "inherit",
  stderr: "inherit",
})

const shutdown = () => {
  vite.kill()
  gateway.kill()
  process.exit(0)
}
process.on("SIGINT", shutdown)
process.on("SIGTERM", shutdown)

console.log(`\n  console: http://127.0.0.1:${VITE_PORT}/`)
console.log(`  gateway: http://127.0.0.1:${GW_PORT}/  (api + ws)\n`)

await Promise.race([gateway.exited, vite.exited])
shutdown()
