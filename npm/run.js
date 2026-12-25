#!/usr/bin/env node
// Launches the downloaded platform binary (installed by install.js).
// On npm 12+, install scripts are blocked by default, so fetch on first run if missing.
const { spawnSync } = require("child_process");
const { existsSync } = require("fs");
const { platform } = require("os");
const { join } = require("path");

const binName = platform() === "win32" ? "ffwiz.exe" : "ffwiz";
const binPath = join(__dirname, "bin", binName);

if (!existsSync(binPath)) {
  const installer = join(__dirname, "install.js");
  // Send installer output to stderr so commands like `ffwiz status --json` stay clean.
  const install = spawnSync(process.execPath, [installer], { stdio: ["ignore", 2, 2] });
  if (install.error || install.status !== 0 || !existsSync(binPath)) {
    console.error("ffwiz: failed to download the binary on first run.");
    console.error("ffwiz: try reinstalling with 'npm install -g --allow-scripts=ffwiz ffwiz'.");
    process.exit(1);
  }
}

const result = spawnSync(binPath, process.argv.slice(2), { stdio: "inherit" });
if (result.error || result.status === null) {
  console.error(`ffwiz: failed to launch ${binPath}${result.error ? `: ${result.error.message}` : ""}`);
  console.error("ffwiz: try reinstalling with 'npm install -g --allow-scripts=ffwiz ffwiz'.");
  process.exit(1);
}
process.exit(result.status);
