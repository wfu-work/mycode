#!/usr/bin/env python3
"""Exercise two local MyCode binaries with synthetic profiles only. Emit JSON."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import sqlite3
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


def seed_database(home, name):
    """Make a real v1 SQLite profile before running either application."""
    db = sqlite3.connect(home / "preferences.json.sqlite")
    try:
        db.executescript("""
            CREATE TABLE workspace (singleton INTEGER PRIMARY KEY, revision INTEGER NOT NULL, settings BLOB NOT NULL);
            CREATE TABLE sessions (id TEXT PRIMARY KEY, ordinal INTEGER NOT NULL, metadata BLOB NOT NULL, messages BLOB);
            CREATE TABLE mirror_pending (id TEXT PRIMARY KEY);
            PRAGMA user_version=1;
        """)
        settings = {"workspace_name": name, "workspace_revision": 1}
        thread = {"id": "fixture", "title": "session-" + name, "provider": "codex"}
        messages = [{"id": "entry", "text": "回滚-" + name, "is_user": True}]
        db.execute("INSERT INTO workspace VALUES(1,1,?)", (json.dumps(settings).encode(),))
        db.execute("INSERT INTO sessions VALUES('fixture',0,?,?)",
                   (json.dumps(thread).encode(), json.dumps(messages).encode()))
        db.commit()
    finally:
        db.close()


def verify_database(profile, name):
    path = profile / "preferences.json.sqlite"
    db = sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)
    try:
        if db.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
            raise ValueError(f"SQLite integrity check failed in {name}")
        prefs = json.loads(db.execute("SELECT settings FROM workspace").fetchone()[0])
        threads = [json.loads(raw) for raw, in db.execute("SELECT metadata FROM sessions ORDER BY ordinal")]
        messages = [json.loads(raw) for raw, in db.execute(
            "SELECT payload FROM session_messages WHERE session_id='fixture' ORDER BY ordinal")]
        if (prefs["workspace_name"] != name
                or [(t["id"], t["title"], t["provider"]) for t in threads] != [("fixture", "session-" + name, "codex")]
                or [(m["id"], m["text"]) for m in messages] != [("entry", "回滚-" + name)]):
            raise ValueError(f"Workspace isolation or history mismatch in {name}")
    finally:
        db.close()


def initialize(previous, candidate, slot):
    home = slot / "profile"
    home.mkdir(parents=True)
    seed_database(home, slot.name)
    if previous:
        run(previous, home, "workspace", "migrate")
        verify_database(home, slot.name)
    source = home / "preferences.json.sqlite"
    before = source.read_bytes()
    run(candidate, home, "workspace", "backup", "--out", slot / "backup")
    if source.read_bytes() != before or (slot / "backup/workspace/preferences.json.sqlite").read_bytes() != before:
        raise ValueError("Backup changed the database")
    if slot.name == "pilot-01":
        damaged = slot / "tampered"
        run(candidate, home, "workspace", "backup", "--out", damaged)
        with (damaged / "workspace/preferences.json.sqlite").open("ab") as dst:
            dst.write(b"x")
        try:
            run(candidate, home, "workspace", "restore", "--from", damaged, "--out", slot / "broken")
        except subprocess.CalledProcessError as exc:
            if "SHA-256 mismatch" not in exc.stderr or (slot / "broken").exists():
                raise
        else:
            raise ValueError("Accepted modified backup")


def verify(binary, profile, target):
    run(binary, profile, "workspace", "export", "--out", target)
    verify_database(target, target.parent.name)
    if (target / "preferences.json").exists() or (target / "threads").exists():
        raise ValueError("Unexpected JSON export")


def restore(previous, candidate, touched):
    for slot in reversed(touched):
        restored = slot / "restored"
        run(candidate, slot / "profile", "workspace", "restore",
            "--from", slot / "backup", "--out", restored)
        if (restored / "preferences.json.sqlite").read_bytes() != (slot / "backup/workspace/preferences.json.sqlite").read_bytes():
            raise ValueError(f"SQLite database changed on rollback in {slot.name}")
        run(previous or candidate, restored, "workspace", "migrate")
        verify_database(restored, slot.name)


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
    baseline.add_argument("--sqlite-v1", action="store_true", help="Rehearse a first release using SQLite v1")
    cli.add_argument("--candidate", type=Path, required=True)
    args = cli.parse_args()
    previous = args.previous.resolve(strict=True) if args.previous else None
    candidate = args.candidate.resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="mycode-pilot-") as tmp:
        root = Path(tmp).resolve()
        old = identify(previous, root) if previous else {"format": "sqlite-v1"}
        new = identify(candidate, root)
        if previous and (old["sha256"] == new["sha256"] or old["version"] == new["version"]):
            cli.error("Use distinct baseline and candidate builds")
        result = {"scope": "synthetic-offline", "previous": old, "candidate": new,
                  "promotion": rehearse(previous, candidate, root / "success", False),
                  "rollback": rehearse(previous, candidate, root / "fault", True)}
        print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
