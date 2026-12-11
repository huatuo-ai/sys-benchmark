# Copyright 2026 The HuaTuo Authors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""Fixed Ray actors with deterministic integer arithmetic and verified results."""

import argparse
import datetime
import json
import math
import os
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlparse

import ray


@ray.remote(num_cpus=1, max_restarts=0, max_task_retries=0)
class Arithmetic:
    def identity(self):
        return os.getpid()

    def compute(self, iterations):
        total = 0
        for i in range(iterations):
            total += (i * i + 17 * i) % 1000003
        return os.getpid(), total


def timestamp():
    return datetime.datetime.now(datetime.timezone.utc).isoformat().replace("+00:00", "Z")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--actors", type=int, default=2)
    parser.add_argument("--iterations", type=int, default=200000)
    parser.add_argument("--port", type=int, default=7070)
    args = parser.parse_args()
    if not 1 <= args.actors <= 64 or not 1000 <= args.iterations <= 10000000:
        parser.error("actors must be 1..64 and iterations 1000..10000000")

    ray.init(num_cpus=args.actors, include_dashboard=False, object_store_memory=128 << 20)
    actors = [Arithmetic.remote() for _ in range(args.actors)]
    pids = ray.get([actor.identity.remote() for actor in actors], timeout=120)
    if len(set(pids)) != args.actors:
        raise RuntimeError("Ray did not create a fixed actor process set")
    checksum = sum((i * i + 17 * i) % 1000003 for i in range(args.iterations))

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            url = urlparse(self.path)
            try:
                if url.path == "/readyz":
                    actual = ray.get([actor.identity.remote() for actor in actors], timeout=10)
                    if actual != pids:
                        raise RuntimeError("Ray actor identity changed")
                    body = {"pids": pids, "actors": args.actors, "iterations": args.iterations, "checksum": checksum}
                elif url.path == "/run":
                    duration = int(parse_qs(url.query)["duration"][0])
                    if not 1 <= duration <= 86400:
                        raise ValueError("duration must be 1..86400 seconds")
                    buckets = [0] * 3000
                    completed = 0
                    started = timestamp()
                    beginning = time.monotonic()
                    deadline = beginning + duration
                    pending = {}
                    for index, actor in enumerate(actors):
                        when = time.monotonic()
                        pending[actor.compute.remote(args.iterations)] = (index, when)
                    while pending:
                        ready, _ = ray.wait(list(pending), num_returns=1, timeout=60)
                        if not ready:
                            raise RuntimeError("Ray computation timed out")
                        for ref in ready:
                            index, when = pending.pop(ref)
                            pid, total = ray.get(ref)
                            if pid != pids[index] or total != checksum:
                                raise RuntimeError("Ray actor changed or arithmetic checksum failed")
                            us = max((time.monotonic() - when) * 1000000, 1)
                            bucket = math.ceil(us) - 1 if us <= 1000 else 1000 + math.ceil(math.log(us / 1000) / math.log(1.01))
                            buckets[min(bucket, len(buckets) - 1)] += 1
                            completed += 1
                            if time.monotonic() < deadline:
                                when = time.monotonic()
                                pending[actors[index].compute.remote(args.iterations)] = (index, when)
                    elapsed = time.monotonic() - beginning
                    total = 0
                    threshold = completed - completed // 100
                    p99 = 0
                    for index, count in enumerate(buckets):
                        total += count
                        if total >= threshold:
                            p99 = (index + 1) / 1000 if index < 1000 else 1.01 ** (index - 1000)
                            break
                    body = {"start": started, "finish": timestamp(), "metrics": {"throughput ops/s": completed / elapsed, "P99 ms": p99}, "pids": pids, "completed": completed, "checksum": checksum, "latency_buckets": buckets}
                else:
                    self.send_error(404)
                    return
                encoded = json.dumps(body).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(encoded)))
                self.end_headers()
                self.wfile.write(encoded)
            except Exception as error:
                self.send_error(500, str(error))

    try:
        HTTPServer(("0.0.0.0", args.port), Handler).serve_forever()
    finally:
        ray.shutdown()


if __name__ == "__main__":
    main()
