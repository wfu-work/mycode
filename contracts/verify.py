"""Validate the workspace v1 schemas, examples, and additive compatibility."""
import argparse
import json
import subprocess
from pathlib import Path

from jsonschema import Draft202012Validator as Validator, FormatChecker
from openapi_spec_validator import validate
from openapi_spec_validator.readers import read_from_filename

ROOT = Path(__file__).resolve().parent
V1 = ROOT / "v1"
MODELS = {
    "pair": "PairResponse", "snapshot": "Snapshot", "create": "CreateThread",
    "send": "SendMessage", "decision": "Decision", "thread": "Thread",
    "diff": "DiffList", "page": "DiffFile", "quotas": "Quotas", "task": "Task",
}


def compatible(old, new, path):
    """Freeze published constraints, allowing new properties, paths and optional parameters."""
    if isinstance(old, dict) and isinstance(new, dict):
        for key, value in old.items():
            if key in {"description", "title", "version"} and isinstance(value, str):
                continue
            if key not in new:
                raise ValueError(f"removed {path}/{key}")
            compatible(value, new[key], f"{path}/{key}")
        if "required" not in old and new.get("required"):
            raise ValueError(f"new required field at {path}")
        for key in ("enum", "minimum", "maximum", "minLength", "maxLength", "pattern",
                    "format", "additionalProperties", "const", "type", "oneOf", "$ref", "security"):
            if key in new and key not in old and not isinstance(new[key], dict):
                raise ValueError(f"new constraint at {path}/{key}")
        if "requestBody" not in old and new.get("requestBody", {}).get("required"):
            raise ValueError(f"new required request body at {path}")
        if "parameters" not in old and any(p.get("required") for p in new.get("parameters", [])):
            raise ValueError(f"new required parameter at {path}")
    elif path.endswith("/parameters") and isinstance(old, list) and isinstance(new, list):
        def index(params):
            return {(p["in"], p["name"]): p for p in params}

        before, after = index(old), index(new)
        compatible(before, after, f"{path}/by-name")
        if any(after[k].get("required") for k in after.keys() - before.keys()):
            raise ValueError(f"new required parameter at {path}")
    elif path.endswith(("/enum", "/required")) and isinstance(old, list):
        if sorted(old) != sorted(new):
            raise ValueError(f"changed {path}")
    elif isinstance(old, list) and isinstance(new, list) and len(old) == len(new):
        for i, (before, after) in enumerate(zip(old, new)):
            compatible(before, after, f"{path}/{i}")
    elif old != new:
        raise ValueError(f"changed {path}")


def check_examples(examples, spec, events, slots, *, baseline=False):
    models = MODELS.copy()
    if not baseline or "models" in examples:
        models["models"] = "Models"
    if not baseline or "handoff" in examples:
        models.update(upload="SendAttachmentMessage", handoff_request="HandoffPreviewInput",
                      handoff_preview="HandoffPreview", handoff="HandoffInput",
                      submission="Submission", changed="Error")
    if not baseline or "workflow_list" in examples:
        models.update(workflow_spec="WorkflowSpec", workflow_list="WorkflowList")
        finished = examples["workflow_finished"]
        Validator(events, format_checker=FormatChecker()).validate(finished)
        if finished["kind"] != "workflow.finished":
            raise ValueError("unexpected workflow event")
        schema = {"components": spec["components"], "$ref": "#/components/schemas/WorkflowFinished"}
        Validator(schema, format_checker=FormatChecker()).validate(finished["payload"])
    for key, path, method in (
        ("search_hits", "/api/v1/search", "post"),
        ("diagnostics", "/api/v1/diagnostics", "get"),
        ("memory", "/api/v1/repos/{id}/memory", "get"),
        ("memory", "/api/v1/repos/{id}/memory", "put"),
    ):
        if not baseline or key in examples:
            response = spec["paths"][path][method]["responses"]["200"]
            Validator(response["content"]["application/json"]["schema"]).validate(examples[key])
    for key, model in models.items():
        schema = {"components": spec["components"], "$ref": f"#/components/schemas/{model}"}
        Validator(schema, format_checker=FormatChecker()).validate(examples[key])
    for key, schema in (("slots", slots), ("event", events), ("resync", events)):
        Validator(schema, format_checker=FormatChecker()).validate(examples[key])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", help="compare with this git revision")
    args = parser.parse_args()
    spec, uri = read_from_filename(str(V1 / "openapi.json"))
    validate(spec, base_uri=uri)
    if spec["info"]["version"].split(".")[0] != "1":
        raise ValueError("v1 must keep major version 1")
    events = json.loads((V1 / "events.schema.json").read_text())
    slots = json.loads((V1 / "sdui.schema.json").read_text())
    for schema in (events, slots, *spec["components"]["schemas"].values()):
        Validator.check_schema(schema)
        for example in schema.get("examples", []):
            Validator({"components": spec["components"], **schema}, format_checker=FormatChecker()).validate(example)
    check_examples(json.loads((V1 / "workspace-v1.json").read_text()), spec, events, slots)
    print(f"Validated {len(spec['paths'])} paths, fixtures and JSON schemas.")
    if not args.base or not args.base.strip("0"):
        return

    def git(*command):
        return subprocess.check_output(["git", *command], cwd=ROOT.parent)

    base = git("rev-parse", "--verify", "--end-of-options", args.base + "^{commit}").decode().strip()
    if not git("ls-tree", base, "contracts/v1"):
        print("Introducing workspace v1, no earlier contract.")
        return

    def previous(filename):
        return json.loads(git("show", f"{base}:contracts/v1/{filename}"))

    for name, doc in (("openapi.json", spec), ("events.schema.json", events), ("sdui.schema.json", slots)):
        compatible(previous(name), doc, name)
    check_examples(previous("workspace-v1.json"), spec, events, slots, baseline=True)
    print(f"Preserved v1 contract and fixtures from {base}.")


if __name__ == "__main__":
    main()
