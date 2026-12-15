"""Check or refresh consumer fixtures from the canonical workspace contract."""

from argparse import ArgumentParser
from hashlib import sha256
from pathlib import Path

root = Path(__file__).resolve().parent
parser = ArgumentParser(description=__doc__)
parser.add_argument("--write", action="store_true", help="update consumer copies")
parser.add_argument("--app", type=Path, default=root.parent.parent / "mycode-app")
parser.add_argument("--server", type=Path, default=root.parent.parent / "mycode-server")
args = parser.parse_args()
fixture = (root / "v1/workspace-v1.json").read_bytes()
digest = sha256(fixture).hexdigest()
stale = []
for repo, destinations in [
    (args.app, ["android/app/src/test/resources", "ios/MyCodeMobileTests"]),
    (args.server, ["internal/ui/client/testdata"]),
]:
    if not repo.is_dir():
        parser.error(f"missing checkout {repo}")
    outputs = {f"{dest}/workspace-v1.json": fixture for dest in destinations}
    outputs["contracts/workspace-v1.sha256"] = "".join(
        f"{digest}  {path}\n" for path in outputs
    ).encode()
    for name, data in outputs.items():
        path = repo / name
        if path.is_file() and path.read_bytes() == data:
            continue
        if args.write:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
            print(f"Updated {path}")
        else:
            stale.append(str(path))
if stale:
    raise SystemExit("Outdated fixtures, run contracts/sync.py --write\n" + "\n".join(stale))
print(f"workspace-v1.json  {digest}")
