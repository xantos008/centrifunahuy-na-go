"""Validate and summarize the optional Redis history timing trial."""

import argparse
import csv
from pathlib import Path
import re
import sys


def command_stats(path):
    return {
        name: tuple(map(int, (calls, usec, rejected, failed)))
        for name, calls, usec, rejected, failed in re.findall(
            r"^cmdstat_([^:]+):calls=(\d+),usec=(\d+),usec_per_call=[0-9.]+,"
            r"rejected_calls=(\d+),failed_calls=(\d+)",
            path.read_text(),
            re.MULTILINE,
        )
    }


def timings(name, durations):
    durations = sorted(durations)
    n = len(durations)
    return {
        f"{name}_total_ns": sum(durations),
        f"{name}_mean_ms": sum(durations) / n / 1e6,
        f"{name}_p50_ms": durations[(n + 1) // 2 - 1] / 1e6,
    }


def summarize(trials, row, uninstrumented=False):
    arm = row["revision"]
    stem = f'{int(row["block"]):02d}-{row["position"]}-{arm}'
    base = trials / stem
    with Path(f"{base}.samples.csv").open(newline="") as stream:
        samples = [list(map(int, values)) for values in csv.reader(stream)]
    count = len(samples)
    if (count != int(row["successful_requests"]) or count != 180
            or int(row["successful_publications"]) != count * 1000
            or any(int(row[key]) for key in ("errors", "dropped", "warm_errors", "warm_dropped"))):
        raise ValueError(f"{stem}: invalid driver counts")

    before = command_stats(Path(f"{base}.before.redis-info.txt"))
    after = command_stats(Path(f"{base}.after.redis-info.txt"))
    delta = {
        command: tuple(end - start for end, start in zip(stats, before.get(command, (0,) * 4)))
        for command, stats in after.items()
    }
    eval_calls, eval_usec, rejected, failed = delta["eval"]
    if (eval_calls != count * 8 or rejected or failed or delta.get("evalsha", (0,))[0]
            or delta["xadd"][0] != count * 1000 or delta["publish"][0] < count * 1000):
        raise ValueError(f"{stem}: invalid measured Redis command counts")

    result = {
        **row,
        "redis_eval_calls": eval_calls,
        "redis_eval_usec_total": eval_usec,
        "redis_eval_mean_ms": eval_usec / count / 1e3,
        "redis_eval_rejected_calls": rejected,
        "redis_eval_failed_calls": failed,
        "redis_evalsha_calls": delta.get("evalsha", (0,))[0],
        "redis_xadd_calls": delta["xadd"][0],
        "redis_publish_calls": delta["publish"][0],
        **timings("http_rtt", [sample[0] for sample in samples]),
    }
    for command in ("xadd", "hget", "hincrby", "expire", "publish"):
        result[f"redis_{command}_usec_total"] = delta[command][1]
    if abs(result["http_rtt_p50_ms"] - float(row["http_p50_ms"])) > 1e-10:
        raise ValueError(f"{stem}: HTTP median differs from driver report")
    if uninstrumented:
        warm_count = int(row["warm_seconds"]) * int(row["requests_per_second"])
        warm_eval, warm_usec, warm_rejected, warm_failed = before["eval"]
        warm_xadd, _, warm_xadd_rejected, warm_xadd_failed = before["xadd"]
        if (any(len(sample) != 1 for sample in samples)
                or int(row["offered_requests"]) != count
                or float(row["duration_s"]) < int(row["scheduled_seconds"])
                or warm_count != 60 or warm_eval != warm_count * 8 or warm_rejected or warm_failed
                or before.get("evalsha", (0,))[0] or warm_xadd != warm_count * 1000
                or warm_xadd_rejected or warm_xadd_failed
                or before["publish"][0] < warm_count * 1000 or any(delta["xadd"][2:])
                or int(row["redis_xadd_calls_with_warmup"]) != after["xadd"][0]):
            raise ValueError(f"{stem}: invalid warm-up counts or uninstrumented samples")
        result.update({
            "warm_redis_eval_calls": warm_eval,
            "warm_redis_eval_usec_total": warm_usec,
            "warm_redis_xadd_calls": warm_xadd,
            "warm_redis_publish_calls": before["publish"][0],
            "redis_eval_usec_per_request": eval_usec / count,
            "combined_cores": float(row["redis_cores"]) + float(row["server_cores"]),
        })
        return result
    if arm == "normal" and all(len(sample) == 1 for sample in samples):
        return result

    if arm != "spans" or any(
        len(sample) != 27 or sample[1] != 8 or sample[2:-1:3] != [128] * 7 + [104]
        for sample in samples
    ):
        raise ValueError(f"{stem}: invalid group sizes or missing timing samples")

    round_trips = [sum(sample[4:-1:3]) for sample in samples]
    gaps = [sum(sample[6:-1:3]) for sample in samples]
    envelope = [sample[0] - rtt - gap - sample[3] - sample[-1]
                for sample, rtt, gap in zip(samples, round_trips, gaps)]
    if min(envelope) < 0:
        raise ValueError(f"{stem}: server spans exceed enclosing HTTP RTT")
    result.update({
        "group_sizes": "128/128/128/128/128/128/128/104",
        **timings("group_rtt_sum", round_trips),
        **timings("intergroup_gap_sum", gaps),
        "group_rtt_outside_eval_mean_ms": (sum(round_trips) - 1000 * eval_usec) / count / 1e6,
        "handler_before_first_call_mean_ms": sum(sample[3] for sample in samples) / count / 1e6,
        "handler_after_last_call_mean_ms": sum(sample[-1] for sample in samples) / count / 1e6,
        "http_outside_handler_spans_mean_ms": sum(envelope) / count / 1e6,
    })
    for group in range(8):
        result[f"group_{group + 1}_rtt_mean_ms"] = sum(sample[4 + group * 3] for sample in samples) / count / 1e6
    return result


def main(trials, uninstrumented_arm=None):
    with (trials / "runs.csv").open(newline="") as stream:
        rows = list(csv.DictReader(stream))
    before_arm, after_arm = ("before-uninstrumented", uninstrumented_arm) if uninstrumented_arm else ("normal", "spans")
    if ([row["revision"] for row in rows] != [before_arm, after_arm, after_arm, before_arm] * 2
            or [int(row["block"]) for row in rows] != [1, 1, 2, 2, 3, 3, 4, 4]):
        raise ValueError("expected four alternating pairs")
    results = [summarize(trials, row, uninstrumented_arm is not None) for row in rows]
    fields = dict.fromkeys(field for result in results for field in result)
    writer = csv.DictWriter(sys.stdout, fields, lineterminator="\n")
    writer.writeheader()
    writer.writerows(results)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("trials", type=Path, help="trial directory")
    parser.add_argument("--uninstrumented", metavar="AFTER_ARM", help="compare two servers without timing spans")
    args = parser.parse_args()
    main(args.trials, args.uninstrumented)
