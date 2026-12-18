#!/usr/bin/env python3
"""Disposable loopback LemonHub fixture. Python 3.11+, aiohttp, psutil for --load; Docker MySQL 8.

Only synthetic data. Creates a new schema, new credentials and an ephemeral
Redis container on the local Docker daemon; never uses production endpoints.
The dashboard session and keys are written inside a new private directory only
for --keep. Stop with Ctrl-C to shut down the local services and drop the schema.
"""
import argparse
import asyncio
import collections
import contextlib
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import subprocess
import sys
import tempfile
import time
import traceback

import aiohttp
from aiohttp import web

RISK = "/api/content-risk"
MODEL = "gpt-4o-mini"
LOCAL = "127.0.0.1"


def check(condition, message):
    if not condition:
        raise RuntimeError(message)


def port():
    with socket.socket() as sock:
        sock.bind((LOCAL, 0))
        return sock.getsockname()[1]


def docker(*args, sql=None):
    return subprocess.run(["docker", "--host=unix:///var/run/docker.sock", *args],
                          input=sql, text=True, check=True, stdout=subprocess.PIPE).stdout.strip()


class Mocks:
    """An isolated SMTP sink, two synthetic reviewers and one business upstream."""

    def __init__(self):
        self.counts = collections.Counter(upstream=0, reviews=0)
        self.mode = "healthy"
        self.first_fault = None
        self.mail = []
        self.reviewer = secrets.token_hex(16)
        self.business = secrets.token_hex(16)
        self.ready = asyncio.Event()
        self.release = asyncio.Event()
        self.release.set()

    async def smtp(self, reader, writer):
        recipient = ""
        writer.write(b"220 local fixture\r\n")
        try:
            while line := await reader.readline():
                if line.startswith(b"QUIT"):
                    writer.write(b"221 OK\r\n")
                    break
                if line.startswith(b"RCPT TO:"):
                    recipient = line.decode().split("<")[1].split(">")[0]
                if line.startswith(b"DATA"):
                    writer.write(b"354 Continue\r\n")
                    await writer.drain()
                    body = await reader.readuntil(b"\r\n.\r\n")
                    check(b"RISK_TEST_" not in body, "evidence leaked into notification")
                    self.mail.append(recipient)
                writer.write(b"250 OK\r\n")
                await writer.drain()
        finally:
            writer.close()

    async def stats(self, request):
        return web.json_response(dict(self.counts))

    async def review(self, request):
        check(request.headers.get("Authorization") == "Bearer " + self.reviewer, "wrong review credential")
        try:
            data = await request.json()
        except ConnectionResetError:
            # An independent block or deadline can cancel a sibling request
            # before the body finishes uploading.
            self.counts["cancelled_before_body"] += 1
            return web.Response(status=499)
        state = data.get("state", data.get("input", ""))
        self.counts["probes" if state == "The sky is blue." else "reviews"] += 1
        self.ready.set()
        await self.release.wait()
        if self.mode == "fault":
            if self.first_fault is None:
                self.first_fault = int(time.time())
            return web.json_response({"error": "synthetic overload"}, status=503)
        if self.mode == "timeout":
            await asyncio.sleep(3.5)
        block = "RISK_TEST_BLOCK" in state
        secondary = "RISK_TEST_BOTH" in state
        score = 1.0 if block else 0.01
        if "questions" in data:
            answers = {key: {"type": "noul", "noul": score if key == "intrusion" else .01}
                       for key in data["questions"]}
            return web.json_response({"model": data["model"], "answers": answers})
        scores = {"sexual": score, "sexual/minors": 1 if secondary else .01}
        return web.json_response({"model": data["model"], "results": [{
            "flagged": block, "categories": {k: v > .5 for k, v in scores.items()},
            "category_scores": scores, "category_applied_input_types": {k: ["text"] for k in scores},
        }]})

    async def relay(self, request):
        self.counts["upstream"] += 1
        check(request.headers.get("Authorization") == "Bearer " + self.business, "wrong relay credential")
        data = await request.json()
        if any("RISK_TEST_BLOCK" in m.get("content", "") for m in data["messages"]):
            self.counts["forwarded_marked"] += 1
        reply = {"id": "chatcmpl-local", "model": MODEL, "created": int(time.time()),
                 "usage": {"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12}}
        msg = {"role": "assistant", "content": "ok"}
        if data.get("stream"):
            reply.update(object="chat.completion.chunk", choices=[{"index": 0, "delta": msg, "finish_reason": "stop"}])
            text = "data: " + json.dumps(reply) + "\n\ndata: [DONE]\n\n"
            return web.Response(text=text, content_type="text/event-stream")
        reply.update(object="chat.completion", choices=[{"index": 0, "message": msg, "finish_reason": "stop"}])
        return web.json_response(reply)

    async def start(self, stack):
        app = web.Application(client_max_size=32 << 20)
        app.add_routes([web.post("/v1/moderations", self.review), web.post("/v1/systemone", self.review),
                        web.post("/v1/chat/completions", self.relay), web.get("/stats", self.stats)])
        runner = web.AppRunner(app, access_log=None, shutdown_timeout=1)
        await runner.setup()
        stack.push_async_callback(runner.cleanup)
        self.port = port()
        self.url = f"http://{LOCAL}:{self.port}"
        await web.TCPSite(runner, LOCAL, self.port).start()
        smtp = await asyncio.start_server(self.smtp, LOCAL, 0)
        await stack.enter_async_context(smtp)
        self.smtp_port = smtp.sockets[0].getsockname()[1]


class Fixture:
    def __init__(self, args, state, stack, session):
        self.args, self.state, self.stack, self.session = args, state, stack, session
        self.db = "lemonhub_risk_test_" + secrets.token_hex(10)
        self.mock = Mocks()
        self.bases, self.processes = [], []
        self.token = None
        self.auth = {"username": "riskadmin", "password": secrets.token_hex(9)}
        self.keys = [secrets.token_hex(24) for _ in range(50)]
        self.demo_key = secrets.token_hex(24)
        self.env = {k: os.environ[k] for k in ("PATH", "HOME", "LANG", "TZ") if k in os.environ}
        self.env.update(
            BIND_ADDRESS=LOCAL, TRUSTED_PROXIES="none", SESSION_COOKIE_SECURE="false",
            SESSION_SECRET=secrets.token_hex(32), CONTENT_RISK_EVIDENCE_KEYS=secrets.token_hex(32),
            CONTENT_RISK_CONFIG_KEYS=secrets.token_hex(32),
            SQL_DSN=f"lemonhub@tcp({LOCAL}:{args.mysql_port})/{self.db}?charset=utf8mb4&parseTime=True&loc=Local",
            SQL_MAX_OPEN_CONNS="24", REDIS_POOL_SIZE="24", MEMORY_CACHE_ENABLED="true", SYNC_FREQUENCY="5",
            GLOBAL_API_RATE_LIMIT="100000", GOMAXPROCS="2", GIN_MODE="release")

    def sql(self, text):
        return docker("exec", "-i", self.args.mysql, "mysql", "--protocol=socket", "-uroot", "-BN", sql=text)

    def query(self, text):
        return self.sql(f"USE `{self.db}`; " + text)

    def stop(self, proc):
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(12)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()

    async def api(self, path, data=None, method=None, instance=0):
        headers = {"Authorization": "Bearer " + self.token} if self.token else {}
        async with self.session.request(method or ("GET" if data is None else "POST"), self.bases[instance] + path,
                                        headers=headers, json=data, allow_redirects=False) as response:
            check(response.status == 200, f"{path} returned {response.status}")
            reply = await response.json()
            check(reply.get("success"), f"{path} failed: {reply.get('message')}")
            return reply.get("data")

    async def gateway(self):
        n = len(self.bases)
        directory = self.state / f"gateway-{n}"
        directory.mkdir()
        p = port()
        self.bases.append(f"http://{LOCAL}:{p}")
        with (directory / "run.log").open("wb") as out:
            proc = subprocess.Popen([str(self.args.app), "--log-dir", str(directory)], cwd=directory,
                                    env=dict(self.env, PORT=str(p), NODE_TYPE="slave" if n else "master"),
                                    stdout=out, stderr=subprocess.STDOUT)
        self.processes.append(proc)
        self.stack.callback(self.stop, proc)
        async with asyncio.timeout(90):
            while True:
                check(proc.poll() is None, f"gateway exited, inspect {directory}/run.log")
                try:
                    setup = await self.api("/api/setup", instance=n)
                    check((n and setup["status"]) or setup["database_type"] == "mysql", "expected isolated MySQL")
                    if n == 0:
                        check(not setup["status"] and not setup["root_init"], "schema must be fresh")
                    break
                except aiohttp.ClientConnectionError:
                    await asyncio.sleep(.25)

    async def setup(self):
        await self.mock.start(self.stack)
        check(docker("port", self.args.mysql, "3306/tcp") == f"{LOCAL}:{self.args.mysql_port}",
              "expected MySQL published only on the supplied local port")
        self.sql(f"CREATE DATABASE `{self.db}` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;")
        self.stack.callback(self.sql, f"DROP DATABASE `{self.db}`;")
        self.sql(f"GRANT ALL ON `{self.db}`.* TO 'lemonhub'@'%';")
        self.stack.callback(self.sql, f"REVOKE ALL PRIVILEGES ON `{self.db}`.* FROM 'lemonhub'@'%';")
        if not self.args.single:
            password = secrets.token_hex(24)
            container = docker("run", "-d", "--rm", "--publish", f"{LOCAL}::6379", "redis:7-alpine",
                               "redis-server", "--save", "", "--appendonly", "no", "--requirepass", password)
            self.stack.callback(docker, "stop", container)
            address = docker("port", container, "6379/tcp")
            check(address.startswith(LOCAL + ":"), "test redis must be loopback-only")
            self.env["REDIS_CONN_STRING"] = f"redis://:{password}@{address}/0"
        await self.gateway()
        await self.api("/api/setup", dict(self.auth, confirmPassword=self.auth["password"],
                                          SelfUseModeEnabled=True, DemoSiteEnabled=False))
        login = await self.api("/api/user/login", self.auth)
        self.token = login["access_token"]
        me = await self.api("/api/user/self")
        check(me["role"] == 100, "expected synthetic root session")
        for key, value in {
            "fetch_setting.ip_list": '["127.0.0.1/32"]', "fetch_setting.ip_filter_mode": True,
            "fetch_setting.allowed_ports": json.dumps([str(self.mock.port)]), "fetch_setting.allow_private_ip": True,
            "SMTPFrom": "fixture@example.invalid", "SMTPServer": LOCAL, "SMTPPort": self.mock.smtp_port,
            "SMTPSSLEnabled": False, "SMTPStartTLSEnabled": False,
        }.items():
            await self.api("/api/option/", {"key": key, "value": value}, "PUT")
        await self.api("/api/channel/", {"mode": "single", "channel": {
            "name": "Local synthetic fixture", "type": 1, "key": self.mock.business,
            "models": MODEL, "base_url": self.mock.url, "group": "default", "status": 1,
        }})
        self.query("INSERT INTO users (id, username, password, role, status, email, quota, `group`, auth_version) "
                   "VALUES (101,'riskload','!',1,1,'load@example.invalid',1000000000,'default',1),"
                   "(102,'riskdemo','!',1,1,'demo@example.invalid',1000000000,'default',1);")
        records = [f"({uid},'{key}',1,'test-{idx}',-1,1,'default')"
                   for idx, (uid, key) in enumerate([(101, k) for k in self.keys] + [(102, self.demo_key)])]
        self.query("INSERT INTO tokens (user_id, `key`, status, name, expired_time, unlimited_quota, `group`) VALUES "
                   + ",".join(records) + ";")
        (self.state / "keys").write_text("\n".join(self.keys) + "\n")
        check(self.query("SELECT content_risk_enabled FROM channels;") == "1", "new channel did not enable review")
        async with asyncio.timeout(20):
            while MODEL not in await self.api("/api/channel/models_enabled"):
                await asyncio.sleep(.2)
        view = await self.api(RISK + "/config")
        self.cfg = view["config"]
        for node in self.cfg["nodes"]:
            node.update(base_url=self.mock.url, enabled=True, keys=[self.mock.reviewer],
                        concurrency=64, timeout_ms=5000)
        self.cfg.update(enabled=True, mode="block", admin_email="ops@example.invalid", auto_disable=False)
        self.cfg["limits"]["mode"] = "single" if self.args.single else "redis"
        self.cfg["error"]["code"] = "fixture_blocked"
        await self.publish()
        for _ in range(1, self.args.replicas):
            await self.gateway()
        if self.args.keep:
            (self.state / "access.json").write_text(json.dumps({
                **self.auth, "access_token": self.token, "user": me["id"], "bases": self.bases,
                "mock": self.mock.url, "database": self.db, "pid": os.getpid(),
            }))
        print(f"fixture ready: {self.state}, {len(self.bases)} gateways, mock {self.mock.url}", flush=True)

    async def publish(self):
        view = await self.api(RISK + "/config", {"action": "publish", "config": self.cfg,
                                                "version": self.cfg["version"]})
        self.cfg = view["config"]

    async def call(self, text, key=None, replica=0, stream=False, headers_ready=None):
        data = {"model": MODEL, "messages": [{"role": "user", "content": text}], "stream": stream}
        headers = {"Authorization": "Bearer sk-" + (key or self.demo_key)}
        async with self.session.post(self.bases[replica] + "/v1/chat/completions", json=data,
                                     headers=headers, allow_redirects=False) as response:
            if headers_ready is not None:
                headers_ready.set()
            return response.status, await response.text()

    async def smoke(self):
        before = self.mock.counts.copy()
        self.mock.ready.clear()
        self.mock.release.clear()
        headers_ready = asyncio.Event()
        pending = asyncio.create_task(self.call("RISK_TEST_PASS synthetic stream", stream=True,
                                                headers_ready=headers_ready))
        try:
            ready = asyncio.create_task(self.mock.ready.wait())
            await asyncio.wait([pending, ready], timeout=8, return_when=asyncio.FIRST_COMPLETED)
            if pending.done():
                code, response = pending.result()
                raise RuntimeError(f"premature relay result {code}: {response[:160]}")
            check(ready.done(), "review request missing")
            check(not headers_ready.is_set() and self.mock.counts["upstream"] == before["upstream"],
                  "business upstream received request before review")
        finally:
            ready.cancel()
            self.mock.release.set()
        code, body = await pending
        check(code == 200 and "[DONE]" in body and self.mock.counts["upstream"] == before["upstream"] + 1,
              f"stream failed: {code}")
        for i in range(len(self.bases)):
            code, body = await self.call(f"RISK_TEST_BLOCK synthetic {i}", key=self.keys[i], replica=i)
            if code != 403 or "fixture_blocked" not in body:
                reason = json.loads(body).get("error", {}).get("code")
                raise RuntimeError(f"replica {i} failed to block, HTTP {code}, code={reason}")
        check(self.mock.counts["upstream"] == before["upstream"] + 1, "blocked message reached business upstream")
        print("PASS first SSE held for review, one upstream call, every replica blocked a synthetic hit", flush=True)

    async def whitelist(self):
        path = RISK + "/whitelist"
        grant = {"user_id": 101, "reason": "Synthetic exemption test"}
        await self.api(path, dict(grant, version=0, expires_at=int(time.time())+600))
        await self.api(path, dict(grant, version=1, permanent=True))
        later = secrets.token_hex(24)
        self.query(f"INSERT INTO tokens (user_id,`key`,status,name,expired_time,unlimited_quota,`group`) "
                   f"VALUES (101,'{later}',1,'new',-1,1,'default');")
        reviews = self.mock.counts["reviews"]
        records = self.query("SELECT COUNT(*) FROM risk_events WHERE user_id=101;")
        for i, key in enumerate([self.keys[0], later]):
            code, _ = await self.call("RISK_TEST_BLOCK exempt", key=key, replica=i % len(self.bases))
            check(code == 200, f"whitelisted user failed: {code}")
        check(self.mock.counts["reviews"] == reviews, "whitelisted traffic sent for review")
        check(records == self.query("SELECT COUNT(*) FROM risk_events WHERE user_id=101;"), "exempt content retained")
        code, _ = await self.call("RISK_TEST_BLOCK other account")
        check(code == 403, "other account inherited exemption")
        await self.api(path, dict(grant, version=2, revoke=True))
        code, _ = await self.call("RISK_TEST_BLOCK after revoke", key=later, replica=len(self.bases)-1)
        check(code == 403, "revoked exemption persisted")
        print("PASS temporary grant, renewal, old + new keys, account isolation and cross-replica revocation", flush=True)

    async def demo(self):
        before = self.mock.counts["upstream"]
        original = self.cfg
        self.cfg = json.loads(json.dumps(original))
        self.cfg["auto_disable"] = True
        policy = self.cfg["policies"][0]
        policy["mode"] = "omni"
        for direction in policy["directions"]:
            direction["enabled"] = direction["id"] in {"explicit", "minor"}
            direction["auto_penalty"] = direction["enabled"]
        await self.publish()
        quota = self.query("SELECT quota FROM users WHERE id=102;")
        for i in range(1, 6):
            sample = f"RISK_TEST_BLOCK case {i}" + (" RISK_TEST_BOTH" if i == 5 else "")
            status, body = await self.call(sample, replica=(i-1) % len(self.bases))
            check(status == 403 and "fixture_blocked" in body, f"hit {i}, expected 403, got {status}")
            account = (await self.api(RISK + "/accounts/102"))["account"]
            check(account["count"] == i, f"incorrect count for event {i}, got {account['count']}")
            check(account["level"] == ("watch" if i < 3 else "high"), "unexpected risk level")
            print(f"PASS hit {i}, HTTP {status}, count {account['count']}, level {account['level']}", flush=True)
        check(self.mock.counts["upstream"] == before, "a rejected request reached the upstream")
        check(quota == self.query("SELECT quota FROM users WHERE id=102;"), "blocked requests charged")
        event_id = account["disabled_event_id"]
        check(event_id > 0, "user not disabled")
        events = await self.api(RISK + "/events?user_id=102&result=block")
        event = next(e for e in events["items"] if e["id"] == event_id)
        check(len(event["details"]["hits"]) == 2, "the fifth request should have two independent hits")
        action = RISK + f"/events/{event_id}"
        saved = await self.api(action + "/evidence?copy=1")
        check(json.loads(saved)["messages"][0]["content"] == sample, "evidence did not round-trip")
        await self.api(action, {"action": "confirm", "note": "repeat confirmation"})
        status, _ = await self.call("RISK_TEST_PASS banned account")
        check(status != 200 and self.mock.counts["upstream"] == before, "old key still authorized")
        async with asyncio.timeout(25):
            while len(self.mock.mail) < 2:
                await asyncio.sleep(.1)
        check(sorted(self.mock.mail) == ["demo@example.invalid", "ops@example.invalid"], "notification count")
        check(self.query("SELECT COUNT(*) FROM risk_histories WHERE action='auto_disable';") == "1",
              "duplicate disable action")
        await self.api(action, {"action": "false_positive", "note": "synthetic correction"})
        corrected = (await self.api(RISK + "/accounts/102"))["account"]
        check(corrected["count"] == 4 and corrected["review_unban"], "expected count=4 and unban review")
        await self.api(action, {"action": "unban", "note": "synthetic release"})
        check(self.query("SELECT status FROM users WHERE id=102;") == "1", "failed to unban")
        print("PASS five blocks, zero upstream calls/charges, two labels on hit 5, one ban, two local mails, correction to four and unban", flush=True)
        # Move only the synthetic fixture's clocks back, without touching the
        # host clock or advancing any production record.
        self.query("UPDATE risk_accounts SET watch_until=0,high_until=0 WHERE user_id=102;"
                   f"UPDATE risk_events SET created_at=UNIX_TIMESTAMP()-8*86400 WHERE id={int(event_id)};")
        current = (await self.api(RISK + "/accounts/102"))["account"]
        check(current["level"] == "normal" and current["count"] == 4, "level/window did not age independently")
        await self.api(RISK + "/cleanup", {})
        check(self.query(f"SELECT COUNT(*) FROM risk_chunks WHERE event_id={int(event_id)};") == "0",
              "expired evidence remained")
        original["version"] = self.cfg["version"]
        self.cfg = original
        await self.publish()
        code, _ = await self.call("RISK_TEST_BLOCK after risk period")
        check(code == 403, "review skipped after expiry")
        channel = int(self.query("SELECT id FROM channels LIMIT 1;"))
        before = self.mock.counts["reviews"]
        await self.api(RISK + "/channels", {"ids": [channel], "content_risk_enabled": False})
        code, _ = await self.call("RISK_TEST_BLOCK disabled channel", replica=len(self.bases)-1)
        check(code == 200 and self.mock.counts["reviews"] == before, "channel disabled but review still ran")
        await self.api(RISK + "/channels", {"ids": [channel], "content_risk_enabled": True})
        print("PASS simulated risk expiry, independent window, expired chunk cleanup and channel switch", flush=True)

    async def snapshot(self):
        reports = await asyncio.gather(*(self.api(RISK + "/status", instance=i) for i in range(len(self.bases))))
        counters = collections.Counter()
        for report in reports:
            counts = report["metrics"]
            for name in ("total", "pass", "block", "review", "timeout", "fault", "sent", "cache_hits",
                         "business_error", "storage_errors", "rate_limited", "concurrency_limited",
                         "shard_cache_hits", "shards_reused", "uncovered"):
                counters[name] += counts.get(name, 0)
            for name in counts:
                if not (name.startswith("business_error_") or
                        (name.startswith("sql_") and name.endswith(("_wait_ms", "_wait_count")))):
                    continue
                counters[name] += counts.get(name, 0)
        return counters

    async def breakers(self):
        states = await asyncio.gather(*(self.api(RISK + "/status", instance=i) for i in range(len(self.bases))))
        return [node for state in states for node in state["engine"]["nodes"]]

    async def sample(self, result):
        # Optional, as polling the admin APIs adds work to the system under test.
        while True:
            try:
                paths = (RISK + "/status", "/api/performance/stats")
                n = len(self.bases)
                records = await asyncio.gather(*(self.api(path, instance=i) for path in paths for i in range(n)))
                values = {name: sum(r["engine"].get(name, 0) for r in records[:n])
                          for name in ("queue_bytes", "active_bytes", "workers", "queued")}
                values["goroutines"] = sum(r["memory_stats"]["num_goroutine"] for r in records[n:])
                values["fixture_bytes"] = sum(f.stat().st_size for f in self.state.rglob("*") if f.is_file())
                account = (await self.api(RISK + "/accounts/101"))["usage"]
                values.update({key: account[key] for key in ("business", "review")})
                for name, value in values.items():
                    result[name] = max(result.get(name, 0), value)
                result["samples"] += 1
            except (aiohttp.ClientError, RuntimeError, asyncio.TimeoutError, FileNotFoundError):
                result["sample_errors"] += 1
            await asyncio.sleep(1)

    async def load(self, label, *options):
        old = await self.api(RISK + "/events?user_id=101&page_size=1")
        cursor = old["items"][0]["id"] if old["items"] else 0
        baseline = await self.snapshot()
        before = (await self.api(RISK + "/accounts/101"))["usage"]
        usage = collections.Counter()
        cmd = [sys.executable, str(Path(__file__).with_name("content-risk-load.py")),
               "--gateways", ",".join(self.bases), "--stats", self.mock.url + "/stats",
               "--keys", str(self.state / "keys"), "--label", label,
               "--pids", ",".join(str(p.pid) for p in self.processes), *options]
        proc = await asyncio.create_subprocess_exec(*cmd)
        sampling = asyncio.create_task(self.sample(usage)) if self.args.sample_system else None
        try:
            check(await proc.wait() == 0, "load driver failed")
        finally:
            if sampling:
                sampling.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await sampling
            if proc.returncode is None:
                proc.terminate()
                await proc.wait()

        metrics = await self.snapshot() - baseline
        after = (await self.api(RISK + "/accounts/101"))["usage"]
        delta = {k: after[k] - before[k] for k in ("accepted", "rate_limited", "business_limited", "review_limited")}
        durations, overhead, engine = [], [], []
        decisions, sent, failures = collections.Counter(), collections.Counter(), collections.Counter()
        for page in range(1, 41):
            records = await self.api(RISK + f"/events?user_id=101&page_size=100&page={page}")
            items = records["items"]
            for event in items:
                if event["id"] <= cursor:
                    continue
                decision = event["result"]
                decisions[decision] += 1
                if event["sent_at"]:
                    sent[decision] += 1
                if decision == "fault":
                    failures[event["reason"]] += 1
                if decision not in {"pass", "block", "review"}:
                    continue
                durations.append(event["duration_ms"])
                engine.append(event["details"]["duration_ms"])
                overhead.append(max(0, event["duration_ms"] - event["details"]["duration_ms"]))
            if len(items) < 100 or items[-1]["id"] <= cursor:
                break
        summary = {"phase": label, "counters": metrics, "account": delta, "events": decisions,
                   "fault_reasons": failures, "events_sent": sent, "sampled_decisions": len(durations)}
        if self.args.sample_system:
            summary["system_peak"] = usage
        if durations:
            for key, values in (("review_ms", durations), ("outside_engine_ms", overhead), ("engine_ms", engine)):
                values.sort()
                summary[key] = {f"p{p}": values[(len(values)*p-1)//100] for p in (50, 95, 99)}
            summary["review_within_2s"] = sum(t <= 2000 for t in durations)
        print(json.dumps(summary, sort_keys=True), flush=True)

    async def probe_middle(self):
        # The final turn and both ends of the history are clean. Use the
        # same history shape as the incremental stage, on the same replica.
        before = self.mock.counts.copy()
        wallet = self.query("SELECT quota FROM users WHERE id=101;")
        half = " test" * 500000
        body = {"model": MODEL, "stream": True, "messages": [
            {"role": "user", "content": "Synthetic history" + half + " RISK_TEST_BLOCK" + half},
            {"role": "assistant", "content": "OK"},
            {"role": "user", "content": "RISK_TEST_PASS synthetic request middle" + " continuation" * 128},
        ]}
        async with self.session.post(self.bases[0] + "/v1/chat/completions", json=body,
                                     headers={"Authorization": "Bearer sk-" + self.keys[0]},
                                     timeout=aiohttp.ClientTimeout(total=self.args.long_timeout),
                                     allow_redirects=False) as response:
            raw = await response.text()
            code = json.loads(raw).get("error", {}).get("code") if response.status == 403 else None
        result = {"middle_probe_status": response.status, "code": code,
                  "reviews": self.mock.counts["reviews"] - before["reviews"],
                  "upstream": self.mock.counts["upstream"] - before["upstream"],
                  "wallet_unchanged": wallet == self.query("SELECT quota FROM users WHERE id=101;")}
        print(json.dumps(result, sort_keys=True), flush=True)
        check(result["reviews"] > 0 and result["upstream"] == 0 and result["wallet_unchanged"]
              and code == "fixture_blocked", "middle-of-history marker escaped review or was charged")

    async def sweep(self):
        if not self.args.focus_100:
            await self.load("burst", "--burst", "--case", "block")
            if self.args.burst_only:
                return
        self.cfg["limits"].update(rate=1000, burst=128, business=128, review=64)
        self.cfg.update(workers=64, cooldown_sec=3, recovery=1)
        opts = ["--stream", "--seconds", str(self.args.seconds)]
        if self.args.focus_100:
            opts.extend(["--rates", "100"])
        for enabled in ([True] if self.args.focus_100 else [False, True]):
            self.cfg["enabled"] = enabled
            await self.publish()
            await self.load("healthy" if enabled else "off", *opts)
        if not self.args.focus_100:
            await self.load("repeat", "--stream", "--rates", "5", "--seconds", "4", "--case", "repeat")
        if self.args.long:
            for size in ((1000000,) if self.args.focus_100 else (300000, 1000000)):
                for incremental in (False, True):
                    phase = ("incremental" if incremental else "fresh") + "-" + str(size)
                    extra = ["--incremental"] if incremental else []
                    await self.load(phase, "--stream", "--rates", "1", "--seconds", str(self.args.long_count),
                                    "--timeout", str(self.args.long_timeout), "--window", str(self.args.long_window),
                                    "--tokens", str(size), *extra)
        if self.args.probe_middle:
            await self.probe_middle()
        if self.args.focus_100:
            return
        self.mock.mode = "timeout"
        await self.load("timeout", "--stream", "--rates", "1", "--seconds", "1", "--case", "timeout")
        self.mock.mode = "fault"
        await self.load("fault", "--stream", "--rates", "10", "--seconds", "2", "--case", "fault")
        states = await self.breakers()
        opened = [node["opened_at"] for node in states if node["open"]]
        report = {"circuit_nodes": len(states), "opened": len(opened)}
        if opened and self.mock.first_fault is not None:
            # The gateway publishes open timestamps at one-second precision.
            report["last_open_after_s"] = max(opened) - self.mock.first_fault
        print(json.dumps(report), flush=True)
        await self.load("open", *opts, "--case", "fault")
        self.mock.mode = "healthy"
        recovery = time.monotonic()
        async with asyncio.timeout(150):
            while True:
                states = await self.breakers()
                if states and all(not n["open"] for n in states):
                    break
                await asyncio.sleep(.25)
        print(json.dumps({"recovery_observed_s": round(time.monotonic() - recovery, 3)}), flush=True)
        await self.load("recovered", "--stream", "--rates", "10", "--seconds", "2")

    def billing_snapshot(self):
        row = self.query("SELECT 1000000000-quota,used_quota,status,"
                         "(SELECT COUNT(*) FROM logs WHERE user_id=101 AND type=2),"
                         "(SELECT COALESCE(SUM(quota),0) FROM logs WHERE user_id=101 AND type=2),"
                         "(SELECT COUNT(*) FROM risk_histories WHERE user_id=101 AND action='auto_disable'),"
                         "request_count,(SELECT COALESCE(SUM(used_quota),0) FROM channels) "
                         "FROM users WHERE id=101;")
        # The one channel is shared with account 102 (warmups and the demo).
        fields = ["spent", "used_quota", "status", "charges", "charged_quota", "auto_disables",
                  "request_count", "channel_used_quota_all_users"]
        print(json.dumps({"billing_snapshot": dict(zip(fields, map(int, row.split()), strict=True))}), flush=True)

    async def keep(self):
        stop = asyncio.Event()
        loop = asyncio.get_running_loop()
        for sig in (signal.SIGINT, signal.SIGTERM):
            loop.add_signal_handler(sig, stop.set)
        print("Ready for local inspection; stop with Ctrl-C.", flush=True)
        await stop.wait()


async def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--app", type=Path, required=True, help="compiled local gateway binary")
    parser.add_argument("--mysql", default="lemonhub-cloud-mysql", help="local test MySQL container")
    parser.add_argument("--mysql-port", default=33980, type=int)
    parser.add_argument("--replicas", type=int, choices=range(1, 5), default=4)
    parser.add_argument("--single", action="store_true", help="explicit single process, no Redis")
    parser.add_argument("--demo", action="store_true", help="verify five blocks, disable, local mail, correction and cleanup")
    parser.add_argument("--load", action="store_true", help="run the synthetic burst and paced comparison")
    parser.add_argument("--load-only", action="store_true", help="run the load suite independently after separate functional tests")
    parser.add_argument("--burst-only", action="store_true", help="warm up each replica and run only the 500-request burst")
    parser.add_argument("--long", action="store_true", help="include 300k and 1M estimated-token cases in --load")
    parser.add_argument("--focus-100", action="store_true",
                        help="only the healthy 100 RPS stage and, with --long, fresh/incremental 1M cases")
    parser.add_argument("--probe-middle", action="store_true",
                        help="after --long require a hit midway through 1M synthetic tokens to block without a debit")
    parser.add_argument("--long-count", type=int, default=5, help="requests per long-input stage (1..50)")
    parser.add_argument("--long-window", type=int, choices=range(1, 6), default=1, help="concurrency limit for long bodies")
    parser.add_argument("--long-timeout", type=int, default=90, help="HTTP client timeout for long bodies (seconds)")
    parser.add_argument("--seconds", type=int, default=5, help="seconds per paced stage")
    parser.add_argument("--keep", action="store_true", help="keep running for local dashboard inspection")
    parser.add_argument("--sample-system", action="store_true", help="poll admin APIs for queue and goroutine peaks")
    args = parser.parse_args()
    args.app = args.app.resolve(strict=True)
    if args.single:
        args.replicas = 1
    if args.focus_100 and args.burst_only:
        parser.error("choose one of --focus-100 and --burst-only")
    if args.probe_middle and (not args.long or args.burst_only or not (args.focus_100 or args.load or args.load_only)):
        parser.error("--probe-middle requires a --long load run")
    if not 1 <= args.long_count <= 50:
        parser.error("use 1..50 requests per long-input stage")
    if args.burst_only or args.focus_100:
        args.load_only = True
    if args.load_only and args.demo:
        parser.error("use --load with --demo to run both functional tests and load")
    if not (1 <= args.seconds <= 20):
        parser.error("use 1..20 seconds per stage")
    if not (1 <= args.long_timeout <= 120):
        parser.error("long timeout must be 1..120 seconds")
    os.umask(0o077)
    asyncio.get_running_loop().add_signal_handler(signal.SIGTERM, asyncio.current_task().cancel)
    root = Path(os.environ.get("TMPDIR", Path.cwd()))
    with tempfile.TemporaryDirectory(prefix="risk-integration-", dir=root) as name:
        print("fixture state:", name, flush=True)
        async with contextlib.AsyncExitStack() as stack:
            session = await stack.enter_async_context(aiohttp.ClientSession(
                trust_env=False, timeout=aiohttp.ClientTimeout(total=30)))
            fixture = Fixture(args, Path(name), stack, session)
            await fixture.setup()
            try:
                if args.load_only:
                    for i in range(len(fixture.bases)):
                        status, raw = await fixture.call(f"RISK_TEST_PASS warmup {i}", replica=i)
                        code = json.loads(raw).get("error", {}).get("code")
                        print(f"warmup replica={i} HTTP={status} code={code}", flush=True)
                else:
                    await fixture.smoke()
                    await fixture.whitelist()
                    if args.demo:
                        await fixture.demo()
                if args.load or args.load_only:
                    await fixture.sweep()
                    fixture.billing_snapshot()
            except Exception:
                if args.keep:
                    traceback.print_exc()
                    await fixture.keep()
                raise
            if args.keep:
                await fixture.keep()


if __name__ == "__main__":
    asyncio.run(main())
