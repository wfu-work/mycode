#!/usr/bin/env python3
"""Exercise two local MyCode binaries with synthetic profiles only. Emit JSON."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile


def run(binary, profile, *args):
    # No inherited config, credentials or actual user profile. Both binaries
    # may be a desktop --version/workspace entry point or a headless build.
    env = {"HOME": str(profile.parent), "MYCODE_HOME": str(profile),
           "PATH": os.defpath, "TMPDIR": str(profile.parent)}
    return subprocess.run([binary, *args], cwd=profile.parent, env=env,
                          text=True, capture_output=True, timeout=30, check=True).stdout


def identify(binary, root):
    version = run(binary, root / "unused", "--version").strip().split()
    if len(version) != 2 or version[0] not in ("mycode", "mycode-serve"):
        raise ValueError("Expected a MyCode executable with a version")
    digest = hashlib.sha256()
    with binary.open("rb") as src:
        for chunk in iter(lambda: src.read(1024 * 1024), b""):
            digest.update(chunk)
    return {"program": version[0], "version": version[1], "sha256": digest.hexdigest()}


def initialize(previous, candidate, slot):
    home = slot / "profile"
    home.mkdir(parents=True)
    preferences = {
        "workspace_name": slot.name,
        "threads": [{"id": "fixture", "title": "session-" + slot.name, "provider": "codex",
                     "messages": [{"id": "entry", "text": "回滚-" + slot.name, "role": "user"}]}],
    }
    (home / "preferences.json").write_text(json.dumps(preferences), encoding="utf-8")
    if previous:
        run(previous, home, "workspace", "migrate")
        verify(previous, home, slot / "before")
    else:
        # First release, with no previous executable available. Keep the
        # legacy single-file fixture for an independent byte comparison.
        (slot / "original.json").write_bytes((home / "preferences.json").read_bytes())
    run(candidate, home, "workspace", "backup", "--out", slot / "backup")


def verify(binary, profile, target):
    run(binary, profile, "workspace", "export", "--out", target)
    prefs = json.loads((target / "preferences.json").read_bytes())
    history = json.loads((target / "threads/fixture.json").read_bytes())
    name = target.parent.name
    threads = [(t["id"], t["title"], t["provider"]) for t in prefs["threads"]]
    messages = [(m["id"], m["text"]) for m in history["messages"]]
    if (prefs["workspace_name"] != name or threads != [("fixture", "session-" + name, "codex")]
            or history["thread_id"] != "fixture" or messages != [("entry", "回滚-" + name)]):
        raise ValueError(f"Workspace isolation or history mismatch in {name}")


def restore(previous, candidate, touched):
    for slot in reversed(touched):
        restored = slot / "restored"
        run(candidate, slot / "profile", "workspace", "restore",
            "--from", slot / "backup", "--out", restored)
        if previous:
            verify(previous, restored, slot / "reverted")
        elif (restored / "preferences.json").read_bytes() != (slot / "original.json").read_bytes():
            raise ValueError(f"Legacy profile changed on rollback in {slot.name}")


def rehearse(previous, candidate, root, inject):
    # Cumulative waves. A failed slot also belongs to the rollback set.
    touched = []
    passed = []
    waves = [1, 5, 20]
    try:
        for count in waves:
            while len(touched) < count:
                slot = root / f"pilot-{len(touched) + 1:02d}"
                initialize(previous, candidate, slot)
                touched.append(slot)
                home = slot / "profile"
                run(candidate, home, "workspace", "migrate")
                if not inject or len(touched) != 5:
                    verify(candidate, home, slot / "after")
                    continue

                db = home / "preferences.json.sqlite"
                if not db.is_file():
                    raise ValueError("No migrated SQLite database to corrupt")
                db.write_bytes(b"invalid SQLite fixture")
                try:
                    verify(candidate, home, slot / "after")
                except subprocess.CalledProcessError as exc:
                    if "not a database" not in exc.stderr:
                        raise
                    return {"passed_cumulative": passed, "stopped_at": count,
                            "fault": "invalid SQLite database", "restored_and_verified": len(touched)}
                raise RuntimeError("Corruption failed to stop the rollout")
            passed.append(count)
        if inject:
            raise RuntimeError("Fault injection did not run")
        return {"passed_cumulative": passed, "verified": len(touched)}
    finally:
        # A failed restore must also fail the drill, including on the expected fault.
        if inject or passed != waves:
            restore(previous, candidate, touched)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    baseline = cli.add_mutually_exclusive_group(required=True)
    baseline.add_argument("--previous", type=Path)
    baseline.add_argument("--legacy-json", action="store_true", help="Rehearse a first release using JSON only")
    cli.add_argument("--candidate", type=Path, required=True)
    args = cli.parse_args()
    previous = args.previous.resolve(strict=True) if args.previous else None
    candidate = args.candidate.resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="mycode-pilot-") as tmp:
        root = Path(tmp).resolve()
        old = identify(previous, root) if previous else {"format": "legacy-json"}
        new = identify(candidate, root)
        if previous and (old["sha256"] == new["sha256"] or old["version"] == new["version"]):
            cli.error("Use distinct baseline and candidate builds")
        result = {"scope": "synthetic-offline", "previous": old, "candidate": new,
                  "promotion": rehearse(previous, candidate, root / "success", False),
                  "rollback": rehearse(previous, candidate, root / "fault", True)}
        print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
