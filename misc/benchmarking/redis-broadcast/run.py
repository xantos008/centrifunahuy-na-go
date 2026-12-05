"""Run balanced, loopback-only Redis broadcast trials against supplied binaries."""

import argparse
from contextlib import contextmanager, ExitStack
import csv
from dataclasses import dataclass
from datetime import datetime
import hashlib
import http.client
import json
import os
from pathlib import Path
import platform
import re
import secrets
import signal
import socket
import subprocess
import time

# Balanced across both position and immediate predecessor in every four blocks.
ORDERS = {2: ((0, 1), (1, 0)), 4: ((0, 1, 3, 2), (1, 2, 0, 3),
                                  (2, 3, 1, 0), (3, 0, 2, 1))}


@dataclass(frozen=True)
class Workload:
    payload_bytes: int
    rate: int
    history_size: int
    channels: int = 1000
    fresh_channels: bool = False


WORKLOADS = {
    "256-no-history": Workload(256, 100, 0),
    "256-history": Workload(256, 30, 20),
    "4096-no-history": Workload(4096, 50, 0),
    "16384-no-history": Workload(16384, 30, 0),
    "256-history-singleton": Workload(256, 800, 20, channels=1),
    "256-history-fresh": Workload(256, 5, 20, fresh_channels=True),
}
ADDR = "127.0.0.1"


def arguments():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True, help="new directory for CSV and logs")
    parser.add_argument("--driver", type=Path, required=True)
    parser.add_argument("--workload", choices=WORKLOADS, required=True)
    parser.add_argument("--blocks", type=int, required=True)
    parser.add_argument("--seconds", type=int, default=6)
    parser.add_argument("--warm", type=int, default=2)
    parser.add_argument("binaries", nargs="+", metavar="REVISION=PATH")
    args = parser.parse_args()
    args.out = args.out.resolve()
    args.driver = args.driver.resolve()
    variants = []
    for value in args.binaries:
        label, sep, path = value.partition("=")
        executable = Path(path).resolve()
        if not sep or not re.fullmatch(r"[a-zA-Z0-9._-]+", label) or not executable.is_file():
            parser.error(f"invalid revision or executable: {value}")
        variants.append((label, executable))
    count = len(variants)
    if count not in ORDERS or len({label for label, _ in variants}) != count:
        parser.error("supply two or four binaries with unique revision labels")
    if args.blocks < count or args.blocks % count:
        parser.error("repeat a whole number of balanced blocks")
    if not 1 <= args.seconds <= 60 or not 1 <= args.warm <= 60:
        parser.error("use 1–60 seconds for each warm-up and measurement")
    return args, variants


def available_port(stack):
    reservation = stack.enter_context(socket.socket())
    reservation.bind((ADDR, 0))
    return reservation.getsockname()[1]


def fixture_ports():
    with ExitStack() as stack:
        return available_port(stack), available_port(stack)


@contextmanager
def process(args, log, env):
    with log.open("wb") as stream:
        child = subprocess.Popen(args, stdout=stream, stderr=subprocess.STDOUT, env=env)
    try:
        yield child
    finally:
        if child.poll() is None:
            child.terminate()
            try:
                child.wait(timeout=5)
            except subprocess.TimeoutExpired:
                child.kill()
                child.wait()


def wait_for(child, ready, log):
    for _ in range(150):
        if child.poll() is not None:
            raise RuntimeError(f"server exited before startup; see {log}")
        try:
            if ready():
                return
        except (OSError, http.client.HTTPException):
            pass
        time.sleep(0.05)
    raise RuntimeError(f"server startup timed out; see {log}")


def http_ready(port):
    connection = http.client.HTTPConnection(ADDR, port, timeout=0.2)
    try:
        connection.request("GET", "/health")
        response = connection.getresponse()
        return response.status == 200
    finally:
        connection.close()


def redis_ready(port):
    with socket.create_connection((ADDR, port), timeout=0.2):
        return True


def redis_info(port):
    output = subprocess.check_output(
        ["redis-cli", "-h", ADDR, "-p", str(port), "INFO", "commandstats"],
        text=True, timeout=5,
    )
    return {name: int(count) for name, count in re.findall(r"^cmdstat_(\w+):calls=(\d+),", output, re.M)}


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def now():
    return datetime.now().astimezone().isoformat(timespec="milliseconds")


def benchmark(args, variants):
    workload = WORKLOADS[args.workload]
    payload_bytes, rate, history_size = workload.payload_bytes, workload.rate, workload.history_size
    env = {key: value for key, value in os.environ.items()
           if not key.startswith(("CEDRAZEKA_", "CENTRIFUGO_", "OTEL_", "GODEBUG",
                                  "GOGC", "GOMEMLIMIT", "GOMAXPROCS", "REDISCLI_AUTH"))}
    server_env = dict(env, GOMAXPROCS="4")
    key = secrets.token_hex(18)
    driver_env = dict(env, GOMAXPROCS="2", BENCHMARK_HTTP_KEY=key)
    hashes = {revision: digest(path) for revision, path in variants}
    driver_hash = digest(args.driver)
    redis_version = subprocess.check_output(["redis-server", "--version"], text=True).split()[2][2:]
    go_version = subprocess.check_output(["go", "version", "-m", args.driver], text=True).splitlines()[0].split()[-1]
    cpu = platform.machine()
    if platform.system() == "Darwin":
        cpu = subprocess.check_output(["sysctl", "-n", "machdep.cpu.brand_string"], text=True).strip()
    args.out.mkdir(mode=0o700)
    # A fresh Redis instance per trial resets history and its process counters.
    with (args.out / "runs.csv").open("x", newline="") as output:
        writer = None
        for block in range(1, args.blocks + 1):
            order = ORDERS[len(variants)][(block - 1) % len(variants)]
            for position, variant in enumerate(order, 1):
                revision, binary = variants[variant]
                prefix = args.out / f"{block:02d}-{position}-{revision}"
                port, redis_port = fixture_ports()
                config = {
                    "http_server": {"address": ADDR, "port": str(port)},
                    "http_api": {"key": key}, "health": {"enabled": True},
                    "prometheus": {"enabled": True}, "usage_stats": {"disabled": True},
                    "log": {"level": "error"},
                    "channel": {"without_namespace": {"history_size": history_size,
                                                      "history_ttl": "60s" if history_size else "0s"}},
                    "engine": {"type": "redis", "redis": {"address": [f"redis://{ADDR}:{redis_port}"]}},
                }
                config_path = Path(f"{prefix}.json")
                config_path.write_text(json.dumps(config) + "\n")
                redis_log = Path(f"{prefix}.redis.log")
                server_log = Path(f"{prefix}.server.log")
                redis_cmd = ["redis-server", "--bind", ADDR, "--port", str(redis_port),
                             "--protected-mode", "yes", "--save", "", "--appendonly", "no", "--dir", str(args.out)]
                try:
                    with process(redis_cmd, redis_log, env) as redis:
                        wait_for(redis, lambda: redis_ready(redis_port), redis_log)
                        with process([binary, "-c", config_path], server_log, server_env) as server:
                            wait_for(server, lambda: http_ready(port), server_log)
                            start = now()
                            load_before = os.getloadavg()[0]
                            command = [args.driver, "-port", str(port), "-rate", str(rate),
                                       "-warm", str(args.warm), "-seconds", str(args.seconds),
                                       "-bytes", str(payload_bytes), "-pid", str(server.pid),
                                       "-redis-pid", str(redis.pid)]
                            if history_size:
                                command.append("-history")
                            if workload.channels != 1000:
                                command.extend(("-channels", str(workload.channels)))
                            if workload.fresh_channels:
                                command.append("-fresh-channels")
                            stats = json.loads(subprocess.check_output(
                                command, env=driver_env, text=True, timeout=args.warm + args.seconds + 20,
                            ))
                            finish = now()
                            counters = redis_info(redis_port)
                finally:
                    config_path.unlink()
                row = {
                    "workload": args.workload, "block": block, "position": position, "revision": revision,
                    "server_sha256": hashes[revision], "driver_sha256": driver_hash,
                    "start": start, "finish": finish, "load_before_1m": round(load_before, 2),
                    "os": platform.platform(), "cpu": cpu, "logical_cpus": os.cpu_count(), "go": go_version,
                    "redis_version": redis_version, "server_gomaxprocs": 4,
                    "driver_gomaxprocs": 2, "history_size": history_size, "payload_bytes": payload_bytes,
                    "warm_seconds": args.warm, "scheduled_seconds": args.seconds, "requests_per_second": rate,
                    "channels": workload.channels, "redis_publish_calls_with_warmup": counters.get("publish", 0),
                    "redis_xadd_calls_with_warmup": counters.get("xadd", 0),
                    **stats,
                    "redis_eval_calls_with_warmup": counters.get("eval", 0),
                    "redis_evalsha_calls_with_warmup": counters.get("evalsha", 0),
                    "redis_hset_calls_with_warmup": counters.get("hset", 0),
                }
                if writer is None:
                    writer = csv.DictWriter(output, row.keys(), lineterminator="\n")
                    writer.writeheader()
                writer.writerow(row)
                output.flush()
                print(f"{args.workload} {block:02d}/{position} {revision}: "
                      f"{stats['server_cores']:.3f} cores, {stats['http_p50_ms']:.3f} ms p50, "
                      f"{stats['http_p99_ms']:.3f} ms p99", flush=True)
                bad = any(stats[name] for name in ("errors", "dropped", "warm_errors", "warm_dropped"))
                offered = rate * args.seconds * workload.channels
                total = rate * (args.warm + args.seconds) * workload.channels
                expected_xadds = total if history_size else 0
                if (bad or stats["successful_publications"] != offered
                        or counters.get("publish", 0) < total or counters.get("xadd", 0) != expected_xadds):
                    raise RuntimeError(f"invalid measured trial: {row}")


def interrupted(signum, _frame):
    raise SystemExit(128 + signum)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, interrupted)
    benchmark(*arguments())
