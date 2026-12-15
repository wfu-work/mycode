#!/usr/bin/env python3
"""Offline checks for the three adjacent release workflows. Requires PyYAML."""
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[1]
REPOS = (ROOT, ROOT.parent / "mycode-app", ROOT.parent / "mycode-server")
TAG = "v0.2.0-rc.1"


def workflow(repo, name="release"):
    path = repo / ".github" / "workflows" / (name + ".yml")
    return yaml.safe_load(path.read_text())["jobs"]


def fixture(command, folder, **variables):
    # Do not inherit credentials. Only execute the metadata / checksum steps.
    env = dict(PATH=os.environ["PATH"], HOME=str(folder), RUNNER_TEMP=str(folder),
               GITHUB_OUTPUT=str(folder / "output"), **variables)
    return subprocess.run(["bash", "-euo", "pipefail", "-c", command],
                          cwd=folder, env=env, text=True, capture_output=True, timeout=15)


class ReleaseChecks(unittest.TestCase):
    def test_distribution_inputs(self):
        desktop, mobile, server = map(workflow, REPOS)
        self.assertEqual((ROOT / "scripts/macos-distribution.sh").read_bytes(),
                         (REPOS[2] / "scripts/release/macos-distribution.sh").read_bytes())
        for jobs, name in [(desktop, "build-macos"), (server, "build-macos"),
                           (desktop, "build-windows"), (mobile, "android"), (mobile, "ios")]:
            with self.subTest(job=name):
                step = next(s for s in jobs[name]["steps"] if "package-" in s.get("run", ""))
                env = step["env"]
                keys = [value for value in env.values() if "secrets." in value]
                self.assertTrue(keys)
                for value in keys:
                    self.assertIn("github.event_name == 'push'", value)
                    self.assertIn("startsWith(github.ref, 'refs/tags/')", value)
                if name.startswith("build-"):
                    self.assertIn("github.event_name == 'push' && '1' || '0'",
                                  env["MYCODE_REQUIRE_DISTRIBUTION"])
                if name == "build-macos":
                    for key in ("MACOS_CERTIFICATE_P12", "APPLE_TEAM_ID", "APPLE_SIGNING_IDENTITY"):
                        self.assertIn("secrets." + key, env[key])
                    if jobs is desktop:
                        self.assertEqual(env["MYCODE_PACKAGE_SERVE"], "1")
                elif name == "build-windows":
                    self.assertIn("-IncludeServe", step["run"])
                    self.assertIn("secrets.WINDOWS_CERTIFICATE_PFX", env["WINDOWS_CERTIFICATE_PFX"])
                elif name == "android":
                    self.assertIn("vars.ANDROID_SIGNER_SHA256", env["ANDROID_SIGNER_SHA256"])

        steps = mobile["publish"]["steps"]
        def position(fragment):
            return next(i for i, s in enumerate(steps) if fragment in s.get("run", ""))
        self.assertLess(position("check_mobile_builds.py"), position("upload-testflight.sh"))
        self.assertLess(position("verify-ios-package.sh"), position("upload-testflight.sh"))
        self.assertIn("steps.builds.outputs.record", steps[-1]["with"]["body"])

    def test_version_inputs(self):
        for repo, name, prefix in [(ROOT, "release", ""), (REPOS[2], "release", ""),
                                   (ROOT, "release-plugins", "plugins-")]:
            jobs = workflow(repo, name)
            step = next(s for job in jobs.values() for s in job["steps"]
                        if s.get("id") in ("version", "meta"))
            command = step["run"].replace("${{ github.repository }}", "local/example")
            for version in ("v1.2.3", TAG, "v1.2.3-beta.0", "v1.1.03", "v1.2.3-foo.1",
                            "v1.2.3\nextra=value", "v1.2.3/other"):
                tag = prefix + version
                with self.subTest(repo=repo.name, tag=tag), tempfile.TemporaryDirectory() as tmp:
                    valid = version in {"v1.2.3", TAG, "v1.2.3-beta.0"}
                    for event in ("push", "workflow_dispatch"):
                        result = fixture(command, Path(tmp), GITHUB_EVENT_NAME=event, TAG=tag,
                                         GITHUB_REF="refs/tags/" + tag,
                                         INPUT_VERSION=tag if event == "workflow_dispatch" else "")
                        self.assertEqual(result.returncode == 0, valid, result.stderr)

    def test_channels(self):
        # Replace gh itself. No query to a real release or tag is made.
        stub = """
        gh() {
          case "$*" in
            *commits/*) echo "$RESOLVED" ;;
            *releases*) printf '%s' "$PUBLISHED" ;;
            *) return 1 ;;
          esac
        }
        """
        for repo, name in [(r, "release") for r in REPOS] + [(ROOT, "release-plugins")]:
            jobs = workflow(repo, name)
            for job in jobs.values():
                if "write" in job.get("permissions", {}).values():
                    for text in ("github.event_name == 'push'", "github.event.created",
                                 "!github.event.deleted", "!github.event.forced", "refs/tags/"):
                        self.assertIn(text, job["if"])
            step = next(s for s in jobs["publish"]["steps"] if s.get("id") == "channel")
            cases = [("v0.2.0", True), ("v0.0.9", False), (TAG, False)]
            if repo == REPOS[1]:
                cases += [("ios-v1.0.0", False), ("android-v0.3.0", True), ("mobile-v1.0.0", True)]
            if name == "release-plugins":
                cases = [("plugins-v1.0.0", None)]
            for tag, latest in cases:
                with self.subTest(repo=repo.name, tag=tag), tempfile.TemporaryDirectory() as tmp:
                    d = Path(tmp)
                    published = "v0.1.0\tfalse\tfalse\nv9.0.0\ttrue\tfalse\nv8.0.0\tfalse\ttrue\n"
                    env = dict(GITHUB_SHA="abc", GITHUB_REF_NAME=tag, GITHUB_REPOSITORY="local/example")

                    def check(sha, releases):
                        return fixture(stub + step["run"], d, RESOLVED=sha, PUBLISHED=releases, **env)

                    result = check("abc", published)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    if latest is not None:
                        self.assertEqual((d / "output").read_text().strip(), f"latest={str(latest).lower()}")
                    self.assertNotEqual(check("moved", published).returncode, 0)
                    self.assertNotEqual(check("abc", published + tag + "\tfalse\tfalse\n").returncode, 0)

    def test_assembly(self):
        desktop = [f"MyCode-{TAG}-macos-{a}.{e}" for a in ("amd64", "arm64") for e in ("zip", "dmg")]
        desktop += [f"MyCode-{TAG}-linux-{a}.tar.gz" for a in ("amd64", "arm64")]
        desktop += [f"MyCode-{TAG}-windows-amd64{s}" for s in (".zip", "-setup.exe", ".msi")]
        desktop += [f"mycode-serve-{TAG}-{o}-{a}.tar.gz" for a in ("amd64", "arm64") for o in ("darwin", "linux")]
        desktop += [f"mycode-serve-{TAG}-windows-amd64.zip"]
        server = [f"mycode-server-{TAG[1:]}-linux-{a}.tar.gz" for a in ("amd64", "arm64")]
        server += [f"mycode-{p}-0.1.0-linux-{a}.mcpkg" for a in ("amd64", "arm64")
                   for p in ("cloud-backup", "ip-guard", "mobile-push-relay")]
        server += [f"MyCode-Server-{TAG[1:]}-darwin-arm64.zip"]
        apk, ipa = f"MyCode-{TAG}-android.apk", f"MyCode-{TAG}-ios.ipa"
        for repo, names, folder in [(ROOT, desktop, "release-artifacts"), (REPOS[2], server, "release-assets"),
                                    (REPOS[1], [apk, ipa], "dist"), (REPOS[1], [apk], "dist"),
                                    (REPOS[1], [ipa.replace(".ipa", "-unsigned.ipa")], "dist")]:
            with self.subTest(repo=repo.name, count=len(names)), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                assets = root / folder
                assets.mkdir()
                step = next(s for s in workflow(repo)["collect"]["steps"] if "sha256sum" in s.get("run", ""))
                cmd = step["run"]
                for platform, suffix in (("android", ".apk"), ("ios", ".ipa")):
                    result = "success" if any(n.endswith(suffix) for n in names) else "skipped"
                    cmd = cmd.replace("${{ needs." + platform + ".result }}", result)
                for name in names:
                    (assets / name).write_bytes(b"fixture")
                    if folder == "dist":
                        sums = "SHA256SUMS.txt" if name == apk else "SHA256SUMS-ios.txt"
                        digest = hashlib.sha256(b"fixture").hexdigest()
                        (assets / sums).write_text(f"{digest}  {name}\n")

                def collect(event="push"):
                    cwd = root / step.get("working-directory", ".")
                    return fixture(cmd, cwd, TAG=TAG, RELEASE_TAG=TAG, VERSION=TAG[1:],
                                   GITHUB_EVENT_NAME=event)

                missing = assets / names[0]
                missing.unlink()
                self.assertNotEqual(collect().returncode, 0)
                missing.write_bytes(b"fixture")
                if names[0].endswith("-unsigned.ipa"):
                    self.assertNotEqual(collect("push").returncode, 0)
                    result = collect("workflow_dispatch")
                else:
                    result = collect()
                self.assertEqual(result.returncode, 0, result.stderr)
                manifest = (assets / "SHA256SUMS.txt").read_text().splitlines()
                self.assertCountEqual([line.split()[1] for line in manifest], names)
                missing.write_bytes(b"modified")
                self.assertNotEqual(fixture("sha256sum --check SHA256SUMS.txt", assets).returncode, 0)


if __name__ == "__main__":
    unittest.main(verbosity=2)
