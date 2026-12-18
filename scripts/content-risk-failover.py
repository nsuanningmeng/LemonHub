#!/usr/bin/env python3
"""Test the admission Lua against a disposable Redis primary and replica.

No host ports. The two Redis containers live on a fresh internal Docker network.
Only synthetic lease IDs are used. No user database or external Redis needed.
"""
import contextlib
from pathlib import Path
import secrets
import subprocess
import time


SCRIPT = (Path(__file__).resolve().parents[1] / "pkg/risklimit/admission.lua").read_text()


def docker(*args):
    cmd = ["docker", "--host=unix:///var/run/docker.sock", *args]
    return subprocess.run(cmd, text=True, check=True, stdout=subprocess.PIPE).stdout.strip()


def wait_for(check):
    deadline = time.monotonic() + 30
    while not check():
        if time.monotonic() >= deadline:
            raise RuntimeError("replication setup timed out")
        time.sleep(.2)


def run(stack):
    name = "risk-test-" + secrets.token_hex(8)
    network = docker("network", "create", "--internal", name)
    stack.callback(docker, "network", "rm", network)
    password = secrets.token_hex(24)

    def start(alias, *extra):
        container = docker("run", "--rm", "-d", "--network", name, "--network-alias", alias,
                           "redis:7-alpine", "redis-server", "--save", "", "--appendonly", "no",
                           "--repl-diskless-sync-delay", "0", "--requirepass", password, *extra)
        stack.callback(docker, "stop", "-t", "2", container)
        return container

    def redis(container, *args):
        return docker("exec", "-e", "REDISCLI_AUTH=" + password, container, "redis-cli", "--raw", *args)

    def lease(container, account, action, request, expected, nonce="owner"):
        # Longer TTL keeps the test independent of docker-exec scheduling.
        prefix = "risk:v1:{0:" + str(account) + "}:relay:"
        value = redis(container, "EVAL", SCRIPT, "3", prefix + "slots", prefix + "state",
                      prefix + "owner:" + request, action, request, nonce, "1", "1", "1", "60000")
        if value != expected and not (expected == "READONLY" and "READONLY" in value):
            raise RuntimeError(f"{action} {request}: wanted {expected}, received {value}")

    primary = start("primary")
    replica = start("standby", "--replicaof", "primary", "6379", "--masterauth", password)
    wait_for(lambda: "master_link_status:up" in redis(replica, "INFO", "replication"))
    lease(primary, 1, "take", "replicated", "0")
    wait_for(lambda: redis(replica, "GET", "risk:v1:{0:1}:relay:owner:replicated") == "owner")
    lease(replica, 1, "renew", "replicated", "READONLY")

    # Partition the standby before another account enters the primary. No
    # traffic is sent back to the old primary once we make the standby writable.
    docker("network", "disconnect", name, replica)
    lease(primary, 2, "take", "unreplicated", "0")
    if redis(replica, "REPLICAOF", "NO", "ONE") != "OK":
        raise RuntimeError("could not promote standby")
    lease(replica, 1, "renew", "replicated", "0")
    lease(replica, 1, "release", "replicated", "0", nonce="stale")
    lease(replica, 1, "take", "contender", "2")
    lease(replica, 2, "renew", "unreplicated", "3")
    lease(replica, 2, "take", "fresh", "0")
    print("PASS read-only rejection, promotion, replicated lease, stale release and missing-lease fencing")
    print("LIMIT a fresh request can reacquire lost quota after unreplicated writes")


if __name__ == "__main__":
    with contextlib.ExitStack() as cleanup:
        run(cleanup)
