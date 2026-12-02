#!/usr/bin/env bun
// Cross-compiles the two binaries: uci_shell + uci_gateway.
//   bun scripts/build.ts            -> host OS/arch
//   bun scripts/build.ts linux      -> linux amd64
//   bun scripts/build.ts mac        -> darwin arm64
//   bun scripts/build.ts win        -> windows amd64
import { mkdirSync } from "node:fs"

type Target = { goos: string; goarch: string; ext: string; tag: string }

const named: Record<string, Target> = {
  linux: { goos: "linux", goarch: "amd64", ext: "", tag: "linux-amd64" },
  mac: { goos: "darwin", goarch: "arm64", ext: "", tag: "darwin-arm64" },
  win: { goos: "windows", goarch: "amd64", ext: ".exe", tag: "windows-amd64" },
}

function hostTarget(): Target {
  const goos =
    process.platform === "darwin" ? "darwin" : process.platform === "win32" ? "windows" : "linux"
  const goarch = process.arch === "arm64" ? "arm64" : "amd64"
  return { goos, goarch, ext: goos === "windows" ? ".exe" : "", tag: `${goos}-${goarch}` }
}

const arg = Bun.argv[2]
const target = arg ? named[arg] : hostTarget()
if (!target) {
  console.error(`unknown target "${arg}" (expected: linux | mac | win)`)
  process.exit(1)
}

mkdirSync("bin", { recursive: true })

const suffix = arg ? `-${target.tag}` : ""
const env = {
  ...process.env,
  GOOS: target.goos,
  GOARCH: target.goarch,
  CGO_ENABLED: "0",
}

const binaries = [
  { name: "uci_gateway", pkg: "./cmd/uci_gateway" },
  { name: "uci_shell", pkg: "./cmd/uci_shell" },
]

for (const b of binaries) {
  const out = `bin/${b.name}${suffix}${target.ext}`
  console.log(`building ${out} (${target.goos}/${target.goarch})`)
  const p = Bun.spawnSync(
    ["go", "build", "-trimpath", "-ldflags", "-s -w", "-o", out, b.pkg],
    { env, stdout: "inherit", stderr: "inherit" },
  )
  if (p.exitCode !== 0) {
    console.error(`build failed: ${b.name}`)
    process.exit(p.exitCode ?? 1)
  }
}
console.log("done.")
