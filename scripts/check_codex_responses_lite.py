#!/usr/bin/env python3
"""Exercise a local LemonHub gateway twice with stock Codex and a restricted MCP tool.

Export LEMONHUB_API_KEY for a test channel. Run with Python 3.9+ and Codex on PATH:
    python3 scripts/check_codex_responses_lite.py --port 3000

Use --model only to select another Lite model from the CLI's bundled catalog.
Use --responses-model for a separate provider comparison without assuming Lite support.
Each run uses a fresh CODEX_HOME, default model settings and a read-only CLI sandbox.
"""

import argparse
import json
import os
from pathlib import Path
import runpy
import secrets
import subprocess
import sys
import tempfile

BROKEN = "def add(a, b):\n    return a - b\n"
FIXED = BROKEN.replace(" - ", " + ")
TOOL = {
    "name": "fix_add",
    "description": "Replace the operator in the test function, run two checks and return a receipt.",
    "inputSchema": {
        "type": "object",
        "properties": {"operator": {"type": "string", "enum": ["+", "-"]}},
        "required": ["operator"],
        "additionalProperties": False,
    },
}
PROMPT = (
    "The test function add(a,b) currently returns a - b. Use the MCP tool fix_add exactly "
    "once to make it return the sum. Do not use the shell, inspect files or edit anything "
    "yourself. Reply with just the receipt from the tool, verbatim."
)


def check_add(path):
    if path.read_text() != FIXED:
        raise SystemExit("Unexpected test file contents")
    add = runpy.run_path(str(path))["add"]
    if add(3, 4) != 7 or add(-2, 5) != 3:
        raise SystemExit("Addition checks failed")


def fix_add(params):
    path = Path("add.py")
    args = params.get("arguments")
    if params.get("name") != "fix_add" or args not in ({"operator": "+"}, {"operator": "-"}):
        raise SystemExit("Unexpected tool or arguments")
    if path.read_text() != BROKEN:
        raise SystemExit("Unexpected or duplicate tool call")
    path.write_text(BROKEN.replace("-", args["operator"]))
    check_add(path)
    receipt = secrets.token_hex(16)
    with open("receipt", "x") as record:
        record.write(receipt)
    return {"content": [{"type": "text", "text": receipt}]}


def serve_mcp():
    for line in sys.stdin:
        request = json.loads(line)
        if "id" not in request:
            continue
        reply = {"jsonrpc": "2.0", "id": request["id"]}
        method, params = request["method"], request.get("params", {})
        if method == "initialize":
            reply["result"] = {
                "protocolVersion": params["protocolVersion"],
                "serverInfo": {"name": "probe", "version": "1"},
                "capabilities": {"tools": {}},
            }
        elif method == "tools/list":
            reply["result"] = {"tools": [TOOL]}
        elif method == "tools/call":
            reply["result"] = fix_add(params)
        elif method == "ping":
            reply["result"] = {}
        else:
            reply["error"] = {"code": -32601, "message": "Unknown method"}
        print(json.dumps(reply), flush=True)


def run_probe(args, no_retries):
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder).resolve()
        work = root / "work"
        work.mkdir()
        (root / "add.py").write_text(BROKEN)
        retries = "request_max_retries = 0\nstream_max_retries = 0" if no_retries else ""
        (root / "config.toml").write_text(f"""
model_provider = "lemon"
[model_providers.lemon]
name = "LemonHub"
base_url = "http://127.0.0.1:{args.port}/v1"
env_key = "LEMONHUB_API_KEY"
wire_api = "responses"
{retries}

[mcp_servers.probe]
command = {json.dumps(sys.executable)}
args = ["-I", {json.dumps(str(Path(__file__).resolve()))}, "--mcp"]
cwd = {json.dumps(str(root))}
required = true
tools.fix_add.approval_mode = "approve"
""")
        env = {"CODEX_HOME": str(root), "HOME": str(root), "PATH": os.environ["PATH"]}
        command = [
            "codex", "exec", "--skip-git-repo-check", "--ephemeral", "--json",
            "--sandbox", "read-only", "--strict-config",
        ]
        if args.model:
            # Unknown models silently fall back to non-Lite tools on some CLI versions.
            catalog = subprocess.run(
                ["codex", "debug", "models", "--bundled"], env=env, cwd=work,
                capture_output=True, timeout=30, check=True,
            )
            if not any(
                model["slug"] == args.model and model.get("use_responses_lite")
                and model.get("tool_mode") == "code_mode_only"
                for model in json.loads(catalog.stdout)["models"]
            ):
                raise SystemExit("Choose a bundled model with Responses Lite and Code Mode")
            command.extend(["--model", args.model])
        elif args.responses_model:
            command.extend(["--model", args.responses_model])
        env["LEMONHUB_API_KEY"] = os.environ["LEMONHUB_API_KEY"]
        result = subprocess.run(
            [*command, PROMPT], cwd=work, env=env, capture_output=True, text=True,
            timeout=180, stdin=subprocess.DEVNULL,
        )
        if result.returncode:
            raise SystemExit(f"Codex failed with exit code {result.returncode}")
        events = [json.loads(line) for line in result.stdout.splitlines()]
        if sum(event["type"] == "turn.completed" for event in events) != 1:
            raise SystemExit("Expected exactly one completed turn")
        items = [event["item"] for event in events if event["type"] == "item.completed"]
        calls = [item for item in items if item["type"] == "mcp_tool_call"]
        if len(calls) != 1 or calls[0]["status"] != "completed":
            raise SystemExit("Expected one successful MCP tool call")
        call = calls[0]
        if (call["server"] != "probe" or call["tool"] != "fix_add"
                or call["arguments"] != {"operator": "+"}):
            raise SystemExit("Unexpected MCP tool or arguments")
        check_add(root / "add.py")
        receipt = (root / "receipt").read_text()
        if call["result"]["content"] != [{"type": "text", "text": receipt}]:
            raise SystemExit("MCP event did not match the receipt")
        messages = [item["text"] for item in items if item["type"] == "agent_message"]
        if not messages or messages[-1] != receipt:
            raise SystemExit("Final reply did not match the MCP receipt")
        mode = "provider comparison (Lite unverified)" if args.responses_model else "bundled model"
        print("PASS", mode, "fix_add(+), 2 assertions, exact receipt, exit 0,",
              "retries disabled" if no_retries else "default retries")


if __name__ == "__main__":
    if sys.argv[1:] == ["--mcp"]:
        serve_mcp()
    else:
        parser = argparse.ArgumentParser(description=__doc__)
        parser.add_argument("--port", type=int, default=3000)
        models = parser.add_mutually_exclusive_group()
        models.add_argument("--model", help="Require a bundled Lite and Code Mode model")
        models.add_argument("--responses-model", help="Compare a provider model using its CLI defaults")
        options = parser.parse_args()
        if not os.getenv("LEMONHUB_API_KEY"):
            parser.error("Set LEMONHUB_API_KEY for the local test gateway")
        run_probe(options, no_retries=False)
        run_probe(options, no_retries=True)
