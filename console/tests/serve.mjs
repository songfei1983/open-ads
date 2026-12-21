import { spawn } from "node:child_process";
import path from "node:path";

const binary = process.env.CONSOLE_E2E_BINARY;
if (!binary || !path.isAbsolute(binary))
  throw new Error("CONSOLE_E2E_BINARY must name the compiled console binary");
const port = process.argv[2] ?? "8083";
const child = spawn(port === "18083" ? binary + "-dev" : binary, [], {
  env: {
    ...process.env,
    CONSOLE_PORT: port,
    CONSOLE_WEB_DIR: path.resolve("web"),
  },
  stdio: "inherit",
});
for (const signal of ["SIGTERM", "SIGINT"])
  process.on(signal, () => child.kill(signal));
child.on("error", () => process.exit(1));
child.on("exit", (code, signal) =>
  process.exit(code ?? (signal === "SIGTERM" ? 0 : 1)),
);
