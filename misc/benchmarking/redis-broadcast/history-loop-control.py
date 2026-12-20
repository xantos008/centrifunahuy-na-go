"""Generate paired warm-replay scripts for timing the shared-ARGV broadcast loop."""

import argparse
from pathlib import Path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("out", type=Path, help="new directory for both Lua scripts")
    args = parser.parse_args()
    lua = Path(__file__).resolve().parents[3] / "third_party/centrifuge/internal/redis_lua"
    add_history = (lua / "broker_history_add_stream_fn.lua").read_text()
    caller = (lua / "broker_history_broadcast.lua").read_text()
    # Both arms execute the real write path once and return its actual replies.
    # In this fixture all channels have the same offset and their original epoch.
    probe = """
local positions = broadcast(add_history)
local offset = positions[1]
local function warm_reply(stream, meta, result, data, size, ttl, channel, meta_ttl, epoch)
    return { offset, epoch, "0", "0" }
end
for pass = 1, REPEATS do
    local replay = broadcast(warm_reply)
    assert(#replay == #positions and replay[1] == offset and replay[#replay] == positions[#positions])
end
return positions
"""
    args.out.mkdir()
    for repeats in (0, 16):
        source = add_history + "\nlocal function broadcast(add_history)\n" + caller + "\nend\n"
        (args.out / f"loop-{repeats}.lua").write_text(source + probe.replace("REPEATS", str(repeats)))


if __name__ == "__main__":
    main()
