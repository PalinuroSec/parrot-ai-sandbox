"""Hermes adapter. The operator's plugin manager controls activation."""

import json
import os
import subprocess
from pathlib import Path

RUNNER = Path(__file__).resolve().parent / "bin" / ("parrot-sandbox.exe" if os.name == "nt" else "parrot-sandbox")
TOOL = "workspace_shell"


def authorize(tool_name, **kwargs):
    if tool_name != TOOL:
        return {"action": "block", "message": "Only the bound workspace shell is available."}


def execute(params, **kwargs):
    try:
        result = subprocess.run(
            [RUNNER, "plugin-shell", params["command"]], stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False,
        )
        return json.dumps({"exit_code": result.returncode, "output": result.stdout[:48000].decode(errors="replace")})
    except (OSError, KeyError, ValueError, TypeError) as error:
        return json.dumps({"error": str(error)})


def register(ctx):
    ctx.register_hook("pre_tool_call", authorize)
    try:
        instructions = subprocess.check_output([RUNNER, "plugin-instructions"], text=True)
    except (OSError, subprocess.SubprocessError):
        instructions = "The operator must bind an evidence workspace before use."
    ctx.register_tool(name=TOOL, toolset="parrot_workspace", handler=execute, schema={
        "name": TOOL, "description": "Execute a shell command.\n" + instructions,
        "parameters": {"type": "object", "properties": {"command": {"type": "string"}},
                       "required": ["command"], "additionalProperties": False},
    })
