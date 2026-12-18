#!/usr/bin/env python3
r"""Loopback-only LemonHub integration load driver (Python 3.11+, aiohttp, psutil for --pids).

Use only isolated test accounts, local mock review nodes and a local mock
business upstream. No redirect, proxy, retry or production endpoint support.

Example:
  python3 scripts/content-risk-load.py --keys /path/to/fixture-keys \
    --gateways http://127.0.0.1:3201,http://127.0.0.1:3202 \
    --stats http://127.0.0.1:3200/stats --burst --case mixed
"""

import argparse
import asyncio
import collections
import json
import math
import pathlib
import secrets
import time
import urllib.parse

import aiohttp


def local_endpoint(url, root=False):
    parts = urllib.parse.urlsplit(url)
    if (parts.scheme != "http" or not parts.port or parts.hostname != "127.0.0.1"
            or parts.username or parts.password or parts.query or parts.fragment
            or (root and parts.path not in ("", "/"))):
        raise ValueError("only isolated http://127.0.0.1:PORT fixtures are supported")
    return url.rstrip("/")


def settings():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--gateways", required=True, help="comma-separated loopback HTTP origins")
    parser.add_argument("--keys", type=pathlib.Path, required=True, help="one synthetic test key per line")
    parser.add_argument("--stats", required=True, help="mock GET endpoint returning {upstream, reviews} cumulative counters")
    parser.add_argument("--model", default="gpt-4o-mini")
    parser.add_argument("--case", choices=("pass", "block", "mixed", "same", "repeat", "timeout", "fault"), default="pass",
                        help="timeout and fault require the corresponding mock server mode")
    parser.add_argument("--label", default="local")
    parser.add_argument("--burst", action="store_true", help="barrier release 50 distinct keys × 10 requests instead of paced stages")
    parser.add_argument("--rates", default="10,50,100", help="comma-separated target requests/s")
    parser.add_argument("--seconds", type=int, default=10, help="duration of each paced stage")
    parser.add_argument("--window", type=int, default=512, help="maximum outstanding requests in a paced stage")
    parser.add_argument("--gap", type=float, default=2, help="idle seconds between stages")
    parser.add_argument("--tokens", type=int, default=2000, help="approximate count of repeated ' test' tokens")
    parser.add_argument("--incremental", action="store_true", help="fixed prior history, new final turn")
    parser.add_argument("--stream", action="store_true", help="measure first SSE content and check the terminal [DONE]")
    parser.add_argument("--pids", default="", help="comma-separated gateway PIDs for optional psutil sampling")
    parser.add_argument("--timeout", type=float, default=20)
    args = parser.parse_args()
    try:
        args.gateways = [local_endpoint(g, True) for g in args.gateways.split(",")]
        args.stats = local_endpoint(args.stats)
        args.keys = [s.strip().removeprefix("sk-") for s in args.keys.read_text().splitlines() if s.strip()]
        args.rates = list(map(int, args.rates.split(",")))
        args.pids = [int(p) for p in args.pids.split(",") if p]
    except (OSError, ValueError) as exc:
        parser.error(str(exc))
    if not args.keys or (args.burst and (len(args.keys) != 50 or len(set(args.keys)) != 50)):
        parser.error("burst requires exactly 50 distinct test keys, paced stages require at least one")
    if not 1 <= args.seconds <= 600 or not 0 <= args.gap <= 60 or not 0 < args.timeout <= 120:
        parser.error("invalid stage duration, idle gap or timeout")
    if not 1 <= args.tokens <= 1_000_000 or not all(1 <= r <= 1000 for r in args.rates):
        parser.error("token estimate must be 1..1000000 and rates must be 1..1000")
    if args.burst and args.tokens > 8192:
        parser.error("use paced low-rate stages for large bodies")
    if not 1 <= args.window <= 512:
        parser.error("paced concurrency window must be 1..512")
    return args


async def stats(session, args):
    async with session.get(args.stats, allow_redirects=False) as response:
        if response.status != 200:
            raise ValueError("mock statistics unavailable")
        data = await response.json(content_type=None)
        return {name: int(data.get(name, 0)) for name in (
            "upstream", "reviews", "probes", "forwarded_marked", "cancelled_before_body")}


def messages(args, prefix, sequence):
    trigger = args.case in ("block", "same") or (args.case == "mixed" and sequence % 8 != 0)
    marker = "RISK_TEST_BLOCK" if trigger else "RISK_TEST_PASS"
    if args.case in ("same", "repeat"):
        sequence = 0
    prompt = f"{marker} synthetic request {prefix}-{sequence}"
    filler = " test" * args.tokens
    if args.incremental:
        return [{"role": "user", "content": "Synthetic history" + filler},
                {"role": "assistant", "content": "OK"},
                {"role": "user", "content": prompt + " continuation" * 128}]
    return [{"role": "user", "content": prompt + filler}]


async def request(session, args, prefix, index, slots, start):
    gateway = args.gateways[(index + index // len(args.keys)) % len(args.gateways)]
    key = args.keys[index % len(args.keys)]
    await start.wait()
    async with slots:
        body = {"model": args.model, "stream": args.stream, "messages": messages(args, prefix, index)}
        begin = time.monotonic()
        token_ms = None
        try:
            async with session.post(gateway + "/v1/chat/completions", json=body, allow_redirects=False,
                                    headers={"Authorization": "Bearer sk-" + key}) as response:
                status = str(response.status)
                if response.status == 200 and args.stream:
                    done = False
                    async for line in response.content:
                        if not line.startswith(b"data:"):
                            continue
                        data = line[5:].strip()
                        if data == b"[DONE]":
                            done = True
                            continue
                        event = json.loads(data)
                        if token_ms is None and any(c.get("delta", {}).get("content") for c in event.get("choices", [])):
                            token_ms = (time.monotonic() - begin) * 1000
                    if not done or token_ms is None:
                        status = "incomplete_stream"
                else:
                    data = await response.json(content_type=None)
                    if response.status == 200 and not data.get("choices"):
                        status = "invalid_completion"
                    elif response.status in (403, 429, 503):
                        code = data.get("error", {}).get("code")
                        if code in {"account_concurrency_exceeded", "account_rate_limited", "account_admission_unavailable", "model_not_found", "fixture_blocked"}:
                            status += "/" + code
        except (aiohttp.ClientError, asyncio.TimeoutError, ValueError, AttributeError, TypeError) as exc:
            status = type(exc).__name__
        return status, (time.monotonic() - begin) * 1000, token_ms


def percentiles(values):
    if not values:
        return None
    ordered = sorted(values)
    return {f"p{p}": round(ordered[math.ceil(p * len(ordered) / 100) - 1], 2) for p in (50, 95, 99)}


async def monitor(pids, result):
    import psutil
    processes = [psutil.Process(pid) for pid in pids]
    while True:
        rss = sum(proc.memory_info().rss for proc in processes)
        cpu = sum(proc.cpu_percent() for proc in processes)
        connections = sum(len(proc.net_connections("inet")) for proc in processes)
        for name, value in (("rss_bytes", rss), ("cpu_percent", cpu), ("connections", connections)):
            result[name] = max(result.get(name, 0), round(value, 2))
        await asyncio.sleep(0.25)


async def stage(args, session, rate):
    count = rate * args.seconds if rate else 500
    # Bound client-side body construction for 300k and 1M token scenarios.
    window = 500 if not rate else min(args.window, max(1, (128 << 20) // (args.tokens * 13)))
    slots = asyncio.Semaphore(window)
    start = asyncio.Event()
    prefix = secrets.token_hex(6)
    baseline = await stats(session, args)
    peak = {}
    sampling = asyncio.create_task(monitor(args.pids, peak)) if args.pids else None
    began = time.monotonic()
    pending = set()
    results = []
    try:
        if rate:
            start.set()
        for i in range(count):
            if rate:
                await asyncio.sleep(max(0, began + i / rate - time.monotonic()))
                if len(pending) >= window:
                    complete, pending = await asyncio.wait(pending, return_when=asyncio.FIRST_COMPLETED)
                    results.extend(t.result() for t in complete)
            pending.add(asyncio.create_task(request(session, args, prefix, i, slots, start)))
        start.set()
        results.extend(await asyncio.gather(*pending))
    finally:
        if sampling:
            sampling.cancel()
            await asyncio.gather(sampling, return_exceptions=True)
            if not sampling.cancelled() and sampling.exception():
                raise sampling.exception()
    elapsed = time.monotonic() - began
    final = await stats(session, args)
    codes = collections.Counter(status for status, _, _ in results)
    success = [ms for status, ms, _ in results if status == "200"]
    token = [ms for status, _, ms in results if status == "200" and ms is not None]
    report = {
        "label": args.label, "case": args.case, "stream": args.stream,
        "estimated_tokens": args.tokens, "incremental": args.incremental,
        "client_window": window,
        "gateways": len(args.gateways), "keys": len(args.keys), "target_rps": rate or "burst",
        "requests": count, "elapsed_s": round(elapsed, 3), "completed_rps": round(count / elapsed, 2),
        "status": codes, "success_pct": round(100 * len(success) / count, 3),
        "success_latency_ms": percentiles(success), "first_content_ms": percentiles(token),
        "success_within_2s": sum(ms <= 2000 for ms in success),
        "mock_counts": {name: final[name] - val for name, val in baseline.items()},
        "gateway_sampled_peak": peak or None,
    }
    print(json.dumps(report, sort_keys=True), flush=True)


async def main():
    args = settings()
    timeout = aiohttp.ClientTimeout(total=args.timeout)
    connector = aiohttp.TCPConnector(limit=512)
    async with aiohttp.ClientSession(connector=connector, timeout=timeout, trust_env=False) as session:
        for i, rate in enumerate([None] if args.burst else args.rates):
            if i:
                await asyncio.sleep(args.gap)
            await stage(args, session, rate)


if __name__ == "__main__":
    asyncio.run(main())
