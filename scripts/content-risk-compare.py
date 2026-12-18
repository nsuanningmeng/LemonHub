#!/usr/bin/env python3
"""Compare paired --focus-100 fixture logs, counting only recorded, sent passes.

Example:
  python3 scripts/content-risk-compare.py --before old-a.log old-b.log \
      --after new-a.log new-b.log
Use an independent fixture for each run. Do not mix the multi-rate sweep with
these logs: its decision counters combine the 10, 50 and 100 RPS stages.
"""

import argparse
import collections
import json
from pathlib import Path


def require(condition, message):
    if not condition:
        raise ValueError(message)


def read_run(path):
    records = [json.loads(line) for line in path.read_text().splitlines() if line.startswith("{")]
    loads = [r for r in records if "label" in r]
    phases = [r for r in records if "phase" in r]
    bills = [r["billing_snapshot"] for r in records if "billing_snapshot" in r]
    require(loads and len(loads) == len(phases) and len(bills) == 1, f"{path}: need a complete --focus-100 run")
    require(loads[0]["label"] == "healthy" and loads[0]["target_rps"] == 100, f"{path}: need --focus-100")
    results = {}
    for load, phase in zip(loads, phases, strict=True):
        label = load["label"]
        require(label == phase["phase"] and label not in results, f"{path}: unexpected or duplicate stage")
        codes = load["status"]
        sent = load["mock_counts"]["upstream"]
        passed = phase["events_sent"].get("pass", 0)
        require(sum(codes.values()) == load["requests"], f"{path}: incomplete status counts")
        require(passed <= sent == codes.get("200", 0) == phase["counters"].get("sent", 0),
                f"{path}: SSE, gateway, mock or pass count mismatch in {label}")
        require(phase["counters"]["total"] == load["requests"], f"{path}: missing requests in {label}")
        options = {k: load[k] for k in ("case", "target_rps", "requests", "stream", "keys", "gateways",
                                         "estimated_tokens", "incremental", "client_window")}
        totals = collections.Counter(requests=load["requests"], sent=sent, passed=passed,
                                     admission_503=codes.get("503/account_admission_unavailable", 0),
                                     limit_429=sum(n for code, n in codes.items() if code.startswith("429/")),
                                     reviews=load["mock_counts"]["reviews"],
                                     review_within_2s=phase.get("review_within_2s", 0))
        results[label] = (options, totals)
    sent = sum(t["sent"] for _, t in results.values())
    bill = bills[0]
    require(all(bill[k] == sent for k in ("spent", "used_quota", "charges", "charged_quota"))
            and bill.get("request_count", sent) == sent and bill["auto_disables"] == 0 and bill["status"] == 1,
            f"{path}: synthetic one-unit billing or account status mismatch")
    return results


def compare(before, after):
    require(len(before) == len(after), "supply one new run per old run")
    output = {}
    for old, new in zip(before, after, strict=True):
        a, b = read_run(old), read_run(new)
        require(a.keys() == b.keys(), "different stages in paired runs")
        for label in a:
            require(a[label][0] == b[label][0], f"{label}: unmatched settings")
            row = output.setdefault(label, {"before": collections.Counter(), "after": collections.Counter()})
            row["before"].update(a[label][1])
            row["after"].update(b[label][1])
    for row in output.values():
        for group in row.values():
            group["sent_pass_pct"] = round(100 * group["passed"] / group["sent"], 2) if group["sent"] else None
            group["success_pct"] = round(100 * group["sent"] / group["requests"], 2)
            group["admission_503_pct"] = round(100 * group["admission_503"] / group["requests"], 2)
    return output


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    for variant in ("before", "after"):
        parser.add_argument("--" + variant, type=Path, nargs="+", required=True)
    args = parser.parse_args()
    try:
        print(json.dumps(compare(args.before, args.after), indent=2))
    except (ValueError, KeyError, OSError) as exc:
        parser.error(str(exc))
