def _build_info_ts_impl(ctx):
    out = ctx.outputs.out
    cmd = r"""
set -euo pipefail
info="$1"
version="$2"
out="$3"

python3 - "$info" "$version" "$out" <<'PY'
import json
import pathlib
import sys

info_path = pathlib.Path(sys.argv[1])
version_path = pathlib.Path(sys.argv[2])
out_path = pathlib.Path(sys.argv[3])

def read_status(path):
    values = {}
    if not path.exists():
        return values
    with path.open("r", encoding="utf-8") as handle:
        for line in handle:
            line = line.rstrip("\n")
            if not line:
                continue
            if " " in line:
                key, value = line.split(" ", 1)
            else:
                key, value = line, ""
            values[key] = value
    return values

info = read_status(info_path)
version = read_status(version_path)

def value(key, default=""):
    return version.get(key, info.get(key, default)).strip()

def raw_value(key, default=""):
    return version.get(key, info.get(key, default))

def list_value(key):
    raw = raw_value(key).rstrip()
    if raw.strip() in ("", "<unknown>"):
        return []
    return [entry.rstrip() for entry in raw.split(",") if entry.strip()]

try:
    build_timestamp_unix = int(value("BUILD_TIMESTAMP") or "0")
except ValueError:
    build_timestamp_unix = 0

data = {
    "gitCommit": value("COMMIT_SHA") or "unknown",
    "gitBranch": value("GIT_BRANCH"),
    "dirtyFiles": list_value("STABLE_GIT_DIRTY_FILES"),
    "builder": value("STABLE_ENKIT_USER"),
    "gitBaseSha": value("STABLE_GIT_MASTER_SHA"),
    "gitBaseDistance": int(value("STABLE_GIT_MASTER_DISTANCE") or "0") if (value("STABLE_GIT_MASTER_DISTANCE") or "0").isdigit() else 0,
    "buildTimestampUnix": build_timestamp_unix,
}

out_path.write_text(
    "export type BuildInfo = {\n"
    "  gitCommit: string;\n"
    "  gitBranch: string;\n"
    "  dirtyFiles: string[];\n"
    "  builder: string;\n"
    "  gitBaseSha: string;\n"
    "  gitBaseDistance: number;\n"
    "  buildTimestampUnix: number;\n"
    "};\n\n"
    f"export const buildInfo: BuildInfo = {json.dumps(data, sort_keys=True)};\n",
    encoding="utf-8",
)
PY
"""
    ctx.actions.run_shell(
        inputs = [ctx.info_file, ctx.version_file],
        outputs = [out],
        command = cmd,
        arguments = [
            ctx.info_file.path,
            ctx.version_file.path,
            out.path,
        ],
    )

build_info_ts = rule(
    implementation = _build_info_ts_impl,
    attrs = {
        "out": attr.output(mandatory = True),
    },
)
