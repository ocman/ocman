"""Exercise dev log-reader lifetime without starting the application or databases."""

import os
from pathlib import Path
import shutil
import signal
import subprocess
import tempfile
import time
import tomllib
import unittest


class DevDataConfigTest(unittest.TestCase):
    def test_frontend_make_targets_install_locked_dependencies_first(self):
        root = Path(__file__).resolve().parent.parent
        for target in ('dev', 'dev-prod', 'dev-prod-watch', 'dev-remote',
                       'dev-frontend', 'build-frontend'):
            with self.subTest(target=target):
                result = subprocess.run(['make', '-n', target], cwd=root,
                                        capture_output=True, text=True, check=True)
                commands = result.stdout
                install = 'pnpm install --frozen-lockfile'
                self.assertEqual(commands.count(install), 1, commands)
                self.assertLess(commands.index(install), commands.index(
                    'pnpm build' if target in ('dev-prod', 'build-frontend')
                    else './scripts/dev.sh' if target != 'dev-frontend'
                    else 'pnpm dev'), commands)

    def test_dev_history_default_is_outside_air_temporary_directory(self):
        root = Path(__file__).resolve().parent.parent
        makefile = (root / "Makefile").read_text()
        self.assertTrue("$(CURDIR)/state_conv.db)" in makefile,
                        "worktree dev history must default to the checkout root")
        self.assertTrue("$(CURDIR)/tmp/state_conv.db)" not in makefile,
                        "dev history must not default to Air's build directory")

    def test_dev_backend_isolates_state_and_keeps_history_path(self):
        # Run the real Makefile recipe in a scratch checkout with a fake air
        # that reports its environment, so no ocman process or database starts.
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            shutil.copy(Path(__file__).resolve().parent.parent / "Makefile", root)
            (root / "bin").mkdir()
            air = root / "bin/air"
            air.write_text('#!/bin/sh\necho "STATE=$OCMAN_STATE_DB"\n'
                           'echo "HISTORY=$OCMAN_CONVERSATIONS_DB"\n')
            air.chmod(0o755)
            env = {k: v for k, v in os.environ.items()
                   if k not in ("OCMAN_STATE_DB", "OCMAN_CONVERSATIONS_DB",
                                "OCMAN_STATEV2_DB", "MAKEFLAGS", "MFLAGS")}
            env["PATH"] = f'{root / "bin"}:{env["PATH"]}'
            result = subprocess.run(["make", "--no-print-directory", "dev-backend"],
                                    cwd=root, env=env, capture_output=True,
                                    text=True, check=True)
            self.assertIn(f"STATE={root}/.dev/state.db", result.stdout)
            self.assertIn(f"HISTORY={root}/state_conv.db", result.stdout)

            env["OCMAN_STATE_DB"] = str(root / "custom/state.db")
            result = subprocess.run(["make", "--no-print-directory", "dev-backend"],
                                    cwd=root, env=env, capture_output=True,
                                    text=True, check=True)
            self.assertIn(f"STATE={root}/custom/state.db", result.stdout)

    def test_main_checkout_keeps_real_databases_and_worktrees_isolate_them(self):
        # The main checkout is the daily driver; only linked worktrees (agent
        # sessions) get checkout-local state and history databases.
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            main = base / "main"
            main.mkdir()
            shutil.copy(Path(__file__).resolve().parent.parent / "Makefile", main)
            (base / "bin").mkdir()
            air = base / "bin/air"
            air.write_text('#!/bin/sh\necho "STATE=[$OCMAN_STATE_DB]"\n'
                           'echo "HISTORY=[$OCMAN_CONVERSATIONS_DB]"\n')
            air.chmod(0o755)
            env = {k: v for k, v in os.environ.items()
                   if k not in ("OCMAN_STATE_DB", "OCMAN_CONVERSATIONS_DB",
                                "OCMAN_STATEV2_DB", "MAKEFLAGS", "MFLAGS")
                   and not k.startswith("GIT_")}
            env["PATH"] = f'{base / "bin"}:{env["PATH"]}'
            git = ["git", "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"]
            subprocess.run(git + ["init", "-q", str(main)], check=True, env=env)
            subprocess.run(git + ["-C", str(main), "add", "Makefile"], check=True, env=env)
            subprocess.run(git + ["-C", str(main), "commit", "-qm", "init"], check=True, env=env)
            worktree = base / "wt"
            subprocess.run(git + ["-C", str(main), "worktree", "add", "-q", str(worktree)],
                           check=True, env=env)

            def databases(cwd):
                return subprocess.run(["make", "--no-print-directory", "dev-backend"],
                                      cwd=cwd, env=env, capture_output=True,
                                      text=True, check=True).stdout

            # Unset or empty: ocman resolves both files to its own data directory.
            self.assertIn("STATE=[]", databases(main))
            self.assertIn("HISTORY=[]", databases(main))
            self.assertIn(f"STATE=[{worktree}/.dev/state.db]", databases(worktree))
            self.assertIn(f"HISTORY=[{worktree}/state_conv.db]", databases(worktree))

            # A source copy without its own repository must not be mistaken for
            # the main checkout that happens to contain it.
            nested = main / "copies/ocman"
            nested.mkdir(parents=True)
            shutil.copy(main / "Makefile", nested)
            self.assertIn(f"STATE=[{nested}/.dev/state.db]", databases(nested))
            self.assertIn(f"HISTORY=[{nested}/state_conv.db]", databases(nested))

            env["OCMAN_STATEV2_DB"] = str(base / "legacy.db")
            self.assertIn(f"HISTORY=[{base}/legacy.db]", databases(main))
            env["OCMAN_CONVERSATIONS_DB"] = str(base / "custom.db")
            self.assertIn(f"HISTORY=[{base}/custom.db]", databases(main))

    def test_air_preserves_conversation_checkpoints_on_exit(self):
        root = Path(__file__).resolve().parent.parent
        with (root / ".air.toml").open("rb") as handle:
            config = tomllib.load(handle)
        self.assertFalse(
            config.get("misc", {}).get("clean_on_exit", False),
            "Air must not delete tmp/: it contains state_conv.db and ingestion checkpoints",
        )


class FrontendWatchTest(unittest.TestCase):
    def test_uses_native_watchers_and_survives_type_errors(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "scripts").mkdir()
            (root / "frontend").mkdir()
            (root / "bin").mkdir()
            shutil.copy(Path(__file__).with_name("watch-frontend-prod.sh"), root / "scripts")
            pnpm = root / "bin/pnpm"
            pnpm.write_text('#!/bin/sh\necho "$*" >> "$WATCH_LOG"\n'
                            'if [ "$2" = tsc ]; then touch "$WATCH_LOG.tsc"; exit 1; fi\n'
                            'while [ ! -f "$WATCH_LOG.tsc" ]; do sleep 0.01; done\n')
            pnpm.chmod(0o755)
            log = root / "commands"
            result = subprocess.run(["bash", "scripts/watch-frontend-prod.sh"], cwd=root,
                                    env=dict(os.environ, PATH=f'{root / "bin"}:{os.environ["PATH"]}', WATCH_LOG=str(log)),
                                    capture_output=True, timeout=15)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(set(log.read_text().splitlines()), {
                "exec tsc -b --watch --preserveWatchOutput", "exec vite build --watch",
            })


class DevLogsTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        (self.root / "scripts").mkdir()
        (self.root / "frontend").mkdir()
        (self.root / "bin").mkdir()
        shutil.copy(Path(__file__).with_name("dev.sh"), self.root / "scripts/dev.sh")
        shutil.copy(Path(__file__).with_name("dev-reap.sh"), self.root / "scripts/dev-reap.sh")
        self.env = dict(os.environ, PATH=f'{self.root / "bin"}:{os.environ["PATH"]}',
                        DEV_TEST_ROOT=str(self.root))
        self.processes = []
        self.addCleanup(self.stop_processes)
        for name in ("air", "pnpm"):
            self.command(name, '''#!/usr/bin/env python3
import os, time
from pathlib import Path
Path(os.environ["DEV_TEST_ROOT"], os.path.basename(__file__) + ".pid").write_text(str(os.getpid()))
print("DEV_TEST_" + os.path.basename(__file__), flush=True)
while True:
    time.sleep(1)
''')
        self.command("lsof", "#!/bin/sh\nexit 0\n")
        self.command("tail", f'''#!/bin/sh
echo $$ > "$DEV_TEST_ROOT/tail.pid"
exec {shutil.which("tail")} "$@"
''')

    def command(self, name, text):
        path = self.root / "bin" / name
        path.write_text(text)
        path.chmod(0o755)

    def stop_processes(self):
        for process in self.processes:
            if process.poll() is None:
                process.kill()
            process.wait()
        for path in self.root.glob("*.pid"):
            try:
                os.kill(int(path.read_text()), signal.SIGKILL)
            except ProcessLookupError:
                pass

    def wait_for(self, condition, message):
        deadline = time.monotonic() + 8
        while time.monotonic() < deadline:
            if condition():
                return
            time.sleep(0.05)
        self.fail(message)

    def start(self):
        output = open(self.root / "output", "ab", buffering=0)
        self.addCleanup(output.close)
        process = subprocess.Popen(
            ["bash", "scripts/dev.sh", "prod"], cwd=self.root, env=self.env,
            stdin=subprocess.DEVNULL, stdout=output, stderr=output,
            start_new_session=True,
        )
        self.processes.append(process)
        self.wait_for(lambda: (self.root / "tail.pid").exists(), "tail never started")
        self.wait_for(lambda: b"DEV_TEST_air" in (self.root / "output").read_bytes(),
                      "backend log never reached terminal")
        return process, int((self.root / "tail.pid").read_text())

    def alive(self, pid):
        result = subprocess.run(["ps", "-o", "stat=", "-p", str(pid)],
                                capture_output=True, text=True, check=False)
        return bool(result.stdout.strip()) and not result.stdout.strip().startswith("Z")

    def test_forced_stop_reaps_log_reader(self):
        process, tail = self.start()
        process.kill()
        process.wait()
        self.wait_for(lambda: not self.alive(tail),
                      "orphan log reader survives and duplicates the next run's output")

    def test_normal_stop_reaps_log_reader(self):
        process, tail = self.start()
        process.terminate()
        process.wait(timeout=8)
        self.wait_for(lambda: not self.alive(tail), "log reader survived normal shutdown")

    def test_logs_are_printed_once(self):
        process, _ = self.start()
        self.wait_for(lambda: b"DEV_TEST_pnpm" in (self.root / "output").read_bytes(),
                      "frontend log never reached terminal")
        process.terminate()
        process.wait(timeout=8)
        output = (self.root / "output").read_bytes()
        self.assertEqual(output.count(b"DEV_TEST_air"), 1)
        self.assertEqual(output.count(b"DEV_TEST_pnpm"), 1)


class DevShutdownTest(unittest.TestCase):
    """Every way a dev run ends must stop all of its jobs, including the
    children of a frontend command whose own parent is already gone."""

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        for d in ("scripts", "frontend", "bin", "pids"):
            (self.root / d).mkdir()
        here = Path(__file__).resolve().parent
        for name in ("dev.sh", "watch-frontend-prod.sh", "dev-reap.sh"):
            if (here / name).exists():
                shutil.copy(here / name, self.root / "scripts" / name)
        self.env = dict(os.environ, PATH=f'{self.root / "bin"}:{os.environ["PATH"]}',
                        DEV_TEST_ROOT=str(self.root))
        # Each fake records itself and a child that ignores its parent's death,
        # like `node vite.js` under a killed `pnpm exec`.
        fake = '''#!/usr/bin/env python3
import os, subprocess, sys, time
from pathlib import Path
pids = Path(os.environ["DEV_TEST_ROOT"], "pids")
pids.joinpath(str(os.getpid())).write_text(" ".join(sys.argv))
child = subprocess.Popen([sys.executable, "-c", "import time\\nwhile True: time.sleep(1)"])
pids.joinpath(str(child.pid)).write_text("child")
while True:
    time.sleep(1)
'''
        for name in ("air", "pnpm"):
            self.command(name, fake)
        # Never let a test reclaim the real dev ports; only answer cwd lookups.
        lsof = shutil.which("lsof")
        self.command("lsof", f'#!/bin/sh\ncase " $* " in *" cwd "*) exec {lsof} "$@";; esac\n'
                     if lsof else "#!/bin/sh\nexit 0\n")
        self.processes = []
        self.addCleanup(self.kill_recorded)

    def command(self, name, text):
        path = self.root / "bin" / name
        path.write_text(text)
        path.chmod(0o755)

    def recorded(self):
        return [int(p.name) for p in (self.root / "pids").iterdir()]

    def alive(self, pid):
        result = subprocess.run(["ps", "-o", "stat=", "-p", str(pid)],
                                capture_output=True, text=True, check=False)
        return bool(result.stdout.strip()) and not result.stdout.strip().startswith("Z")

    def kill_recorded(self):
        for process in self.processes:
            if process.poll() is None:
                process.kill()
            process.wait()
        for pid in self.recorded():
            self.kill_pid(pid)

    @staticmethod
    def kill_pid(pid):
        try:
            os.kill(pid, signal.SIGKILL)
        except ProcessLookupError:
            pass

    def wait_for(self, condition, message, timeout=10):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if condition():
                return
            time.sleep(0.05)
        self.fail(message)

    def start(self):
        process = subprocess.Popen(
            ["bash", "scripts/dev.sh", "prod-watch"], cwd=self.root, env=self.env,
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL, start_new_session=True,
        )
        self.processes.append(process)
        # air, pnpm preview, the type checker and vite, each with a child.
        self.wait_for(lambda: len(self.recorded()) == 8, "dev jobs never started")
        return process

    def assert_all_stopped(self, message):
        self.wait_for(lambda: not [p for p in self.recorded() if self.alive(p)],
                      f"{message}: {[p for p in self.recorded() if self.alive(p)]}")

    def test_terminal_hangup_stops_every_job(self):
        # Closing the tmux pane or terminal hangs up the whole foreground group.
        process = self.start()
        os.killpg(process.pid, signal.SIGHUP)
        process.wait(timeout=10)
        self.assert_all_stopped("jobs outlived a terminal hangup")

    def test_group_terminate_stops_every_job(self):
        process = self.start()
        os.killpg(process.pid, signal.SIGTERM)
        process.wait(timeout=10)
        self.assert_all_stopped("jobs outlived SIGTERM to the process group")

    def test_reaper_stops_jobs_of_a_killed_run(self):
        # SIGKILL skips every trap; the next `make kill-dev` must clean up.
        process = self.start()
        process.kill()
        process.wait()
        subprocess.run(["bash", "scripts/dev-reap.sh"], cwd=self.root, env=self.env,
                       check=True, capture_output=True, timeout=20)
        self.assert_all_stopped("make kill-dev left jobs of a killed run")

    def test_start_reaps_watchers_of_a_killed_run(self):
        old = self.start()
        old.kill()
        old.wait()
        stale = self.recorded()
        (self.root / "pids").rename(self.root / "stale-pids")
        (self.root / "pids").mkdir()
        self.addCleanup(lambda: [self.kill_pid(p) for p in stale])
        new = self.start()
        self.wait_for(lambda: not [p for p in stale if self.alive(p)],
                      "a new run kept the previous run's watchers alive")
        self.assertIsNone(new.poll(), "reaping must spare the new run")

    def test_reaper_spares_other_checkouts(self):
        with tempfile.TemporaryDirectory() as other:
            vite = Path(other) / "vite"
            vite.write_text("#!/usr/bin/env python3\nimport time\ntime.sleep(60)\n")
            vite.chmod(0o755)
            stranger = subprocess.Popen([str(vite), "build", "--watch"], cwd=other)
            self.addCleanup(stranger.wait)
            self.addCleanup(stranger.kill)
            subprocess.run(["bash", "scripts/dev-reap.sh"], cwd=self.root, env=self.env,
                           check=True, capture_output=True, timeout=20)
            self.assertIsNone(stranger.poll(), "reaper killed another checkout's watcher")


class FrontendWatchSignalTest(unittest.TestCase):
    def test_terminate_stops_wrapper_and_watchers_promptly(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for d in ("scripts", "frontend", "bin"):
                (root / d).mkdir()
            shutil.copy(Path(__file__).with_name("watch-frontend-prod.sh"), root / "scripts")
            pnpm = root / "bin/pnpm"
            pnpm.write_text("#!/bin/sh\necho $$ >> \"$WATCH_LOG\"\nexec sleep 60\n")
            pnpm.chmod(0o755)
            log = root / "pids"
            wrapper = subprocess.Popen(
                ["bash", "scripts/watch-frontend-prod.sh"], cwd=root,
                env=dict(os.environ, PATH=f'{root / "bin"}:{os.environ["PATH"]}',
                         WATCH_LOG=str(log)),
                start_new_session=True)
            try:
                deadline = time.monotonic() + 8
                while time.monotonic() < deadline and not (
                        log.exists() and len(log.read_text().split()) == 2):
                    time.sleep(0.05)
                wrapper.terminate()
                # A trap deferred behind a foreground command never runs.
                wrapper.wait(timeout=3)
                for pid in map(int, log.read_text().split()):
                    deadline = time.monotonic() + 3
                    while time.monotonic() < deadline:
                        try:
                            os.kill(pid, 0)
                        except ProcessLookupError:
                            break
                        time.sleep(0.05)
                    else:
                        self.fail(f"watcher {pid} outlived the wrapper")
            finally:
                try:
                    os.killpg(wrapper.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                wrapper.wait()


if __name__ == "__main__":
    unittest.main()
