"""Compare isolated worker startup and resident generation with identical inputs."""
import json
import os
from pathlib import Path
import statistics
import subprocess
import sys
import time

worker = Path(__file__).resolve().parents[1] / "internal/qwen/worker.py"
prompt = [{"role": "user", "content": "用中文简述推理网关的三个作用。"}]
for directory in sys.argv[1:]:
    start = time.monotonic()
    with subprocess.Popen([sys.executable, "-I", str(worker), directory, "256", "32", "resident"],
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                          env=dict(os.environ, HF_HUB_OFFLINE="1", TOKENIZERS_PARALLELISM="false")) as proc:
        try:
            if not json.loads(proc.stdout.readline()).get("ready"):
                raise RuntimeError("startup failed")
            startup = time.monotonic() - start
            samples = []
            for run in range(6):
                start = time.monotonic()
                print(json.dumps(prompt), file=proc.stdin, flush=True)
                first = None
                while True:
                    event = json.loads(proc.stdout.readline())
                    elapsed = time.monotonic() - start
                    if event.get("text") and first is None:
                        first = elapsed
                    if "output" in event:
                        if first is None:
                            raise RuntimeError("empty response")
                        if run:
                            samples.append((first, elapsed, event["output"] / elapsed))
                        break
            print(directory, "load_s", round(startup, 3), "median TTFT_s total_s tokens/s",
                  *(round(statistics.median(col), 3) for col in zip(*samples)), flush=True)
        finally:
            proc.kill()
