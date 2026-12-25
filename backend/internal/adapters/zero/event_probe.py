"""Run one isolated Zero connector. Read private configuration only from SSH stdin."""
import json
import socket
import subprocess
import sys
import tempfile
import time


def snapshot(path):
    with socket.socket(socket.AF_UNIX) as client:
        client.settimeout(2)
        client.connect(path)
        client.sendall(b'{"type":"query","id":1,"request":{"sinks":{}}}\n')
        with client.makefile("rb") as stream:
            frame = json.loads(stream.readline(65536))
        for sink in frame["result"]["sinks"]["sinks"]:
            if sink["name"] == "zboard":
                return sink


with tempfile.TemporaryDirectory(prefix="zb-event-", dir="/tmp") as work:
    with open(work + "/probe.json", "x") as config:
        json.dump(json.load(sys.stdin), config)
    path = work + "/control.sock"
    proc = subprocess.Popen(
        ["/usr/local/bin/zero", "run", "--parent-lifetime-stdin",
         "--control-socket", path, "probe.json"],
        stdin=subprocess.PIPE, stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL, cwd=work,
    )
    try:
        until = time.monotonic() + 15
        while time.monotonic() < until and proc.poll() is None:
            time.sleep(0.1)
            try:
                state = snapshot(path)
            except (FileNotFoundError, ConnectionRefusedError, socket.timeout):
                continue
            if state and (state.get("last_success_at_unix_ms") or state.get("last_failure_at_unix_ms")):
                print(json.dumps(state))
                break
    finally:
        proc.stdin.close()
        try:
            proc.wait(timeout=1)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
