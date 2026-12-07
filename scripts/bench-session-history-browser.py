#!/usr/bin/env python3
"""Run the mobile history workload against a compiled internal/server test binary."""

import os
from pathlib import Path
import subprocess
import sys


root = Path(__file__).resolve().parents[1]
binary = Path(sys.argv[1]).resolve()
with subprocess.Popen(
    [binary, "-test.run", "^TestServeSessionHistoryFixture$"],
    cwd=root,
    env={**os.environ, "OCMAN_SERVE_SESSION_HISTORY": "1"},
    stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
) as server:
    env = {**os.environ, "E2E_NO_WEBSERVER": "1"}
    for line in server.stdout:
        if line.startswith("SESSION_HISTORY_"):
            key, url = line.strip().split("=", 1)
            env[key] = url
            if "SESSION_HISTORY_1" in env and "SESSION_HISTORY_4" in env:
                break
        else:
            print(line, end="", flush=True)
    else:
        sys.exit("Fixture did not start")
    try:
        subprocess.run([
            "pnpm", "exec", "playwright", "test", "session-history-performance.spec.ts",
            "--project=chromium", "--workers=1", f"--repeat-each={sys.argv[2] if len(sys.argv) > 2 else 7}",
        ], cwd=root / "frontend", env=env, check=True)
    finally:
        server.stdin.close()
