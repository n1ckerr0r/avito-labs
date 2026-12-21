#!/usr/bin/env python3
"""Compare two service binaries against the same Push fault injection.

Requires DATABASE_URL, PUSH_HTTP_URL, PUSH_ADMIN_URL, OTEL_EXPORTER_OTLP_ENDPOINT,
and METRICS_URL. Uses fresh trips and restores Push behaviour in a finally block.
"""
import argparse
import json
import os
from pathlib import Path
import signal
import subprocess
import time
import urllib.request
import uuid


def request(url, data=None):
    payload = None if data is None else json.dumps(data).encode()
    req = urllib.request.Request(url, payload, {"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=10) as response:
        return response.read()


def run(binary, name, output):
    env = {}
    for line in Path(".env.example").read_text().splitlines():
        if line and not line.startswith("#") and "=" in line:
            key, value = line.split("=", 1)
            env[key] = value
    env.update(os.environ)
    env.update(HTTP_ADDR="127.0.0.1:18085", GRPC_ADDR="127.0.0.1:19085",
               BROKER_BROKERS="", PUSH_GRPC_ADDR="", OTEL_SERVICE_NAME=name,
               POSITION_CHECK_INTERVAL="1s", POSITION_STALE_AFTER="1ms")
    base = "http://127.0.0.1:18085"
    admin = env["PUSH_ADMIN_URL"] + "/admin/behaviour"
    trips = []
    with (output / (name + ".log")).open("w") as log:
        process = subprocess.Popen([binary], env=env, stdout=log, stderr=log)
        try:
            for attempt in range(100):
                if process.poll() is not None:
                    raise RuntimeError("service exited; see experiment log")
                try:
                    request(base + "/ready")
                    break
                except (OSError, urllib.error.URLError):
                    time.sleep(.1)
            else:
                raise RuntimeError("service did not become ready")
            for _ in range(12):
                body = {"user_id": str(uuid.uuid4()), "driver_id": str(uuid.uuid4()),
                        "start_point": {"latitude": 1, "longitude": 2},
                        "end_point": {"latitude": 2, "longitude": 3}, "price": 100}
                trip = json.loads(request(base + "/api/v1/trips", body))
                trips.append(trip["id"])
            for phase, behaviour, duration in [
                ("healthy", {"fail_rate": 0, "latency_ms": 0}, 17),
                ("fault", {"fail_rate": .5, "latency_ms": 2000}, 20),
                ("recovery", {"fail_rate": 0, "latency_ms": 0}, 17),
            ]:
                request(admin, behaviour)
                print(name, phase, flush=True)
                for _ in range(duration):
                    for trip_id in trips:
                        request(base + "/api/v1/trips/" + trip_id)
                    time.sleep(1)
                snapshot = request(env["METRICS_URL"]).decode()
                (output / (name + "-" + phase + ".prom")).write_text(snapshot)
            # Also check cache invalidation through the public API.
            request(base + "/api/v1/trips/" + trips[0] + "/finish", {})
            assert json.loads(request(base + "/api/v1/trips/" + trips[0]))["status"] == "completed"
        finally:
            request(admin, {"fail_rate": 0, "latency_ms": 0})
            for trip_id in trips[1:]:
                try:
                    request(base + "/api/v1/trips/" + trip_id + "/finish", {})
                except OSError:
                    pass
            process.send_signal(signal.SIGTERM)
            try:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("before")
    parser.add_argument("after")
    parser.add_argument("--output", default="/tmp/lab5-observations")
    args = parser.parse_args()
    directory = Path(args.output)
    directory.mkdir(parents=True, exist_ok=True)
    run(args.before, "lab5-before", directory)
    run(args.after, "lab5-after", directory)
