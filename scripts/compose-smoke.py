"""Exercise a dedicated Musicano Compose instance with generated audio."""

import argparse
import array
import json
import math
import os
from pathlib import Path
import secrets
import sys
import time
from urllib.error import URLError
from urllib.request import Request, urlopen
import wave


def prepare(directory):
    directory.mkdir(parents=True, exist_ok=True)
    samples = array.array("h", (
        int(12000 * math.sin(2 * math.pi * 440 * frame / 16000))
        for frame in range(32000)
    ))
    if sys.byteorder == "big":
        samples.byteswap()
    with wave.open(str(directory / "smoke-tone.wav"), "wb") as audio:
        audio.setparams((1, 2, 16000, 0, "NONE", ""))
        audio.writeframes(samples.tobytes())


def poll(action, timeout=30):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            result = action()
            if result:
                return result
        except URLError:
            pass
        time.sleep(0.2)
    raise RuntimeError("Timed out waiting for the Compose smoke-test state")


def verify(args):
    def call(path, payload=None, access=None, headers=None):
        fields = dict(headers or {})
        if access:
            fields["Authorization"] = "Bearer " + access
        data = None
        if payload is not None:
            fields["Content-Type"] = "application/json"
            data = json.dumps(payload).encode()
        with urlopen(Request(args.url + path, data, fields), timeout=5) as response:
            return response.status, response.read()

    poll(lambda: call("/healthz")[0] == 200)
    server = json.loads(call("/api/v1/server")[1])
    if args.existing:
        saved = json.loads(args.state.read_text(encoding="utf-8"))
        access, track_id = saved["access"], saved["track_id"]
        assert not server["setup_required"] and server["id"] == saved["server_id"]
        favourites = json.loads(call("/api/v1/favourites", access=access)[1])
        assert any(track["id"] == track_id for track in favourites["tracks"])
    else:
        assert server["setup_required"]
        password = secrets.token_urlsafe(24)
        user = {"username": "smoke-test", "password": password}
        setup = {**user, "setup_key": os.environ["MUSICANO_SETUP_KEY"]}
        assert call("/api/v1/auth/setup", setup)[0] == 201
        access = json.loads(call("/api/v1/auth/login", user)[1])["access_token"]

        def indexed_track():
            result = json.loads(call("/api/v1/tracks?q=smoke-tone", access=access)[1])
            return next((item for item in result["tracks"] if item["title"] == "smoke-tone"), None)

        track = poll(indexed_track)
        track_id = track["id"]

        def analyzed():
            result = json.loads(call(f"/api/v1/analysis/tracks/{track_id}", access=access)[1])
            return result.get("state") == "ready"

        poll(analyzed)
        assert call("/api/v1/favourites", {"track_id": track_id}, access)[0] == 204
        args.state.write_text(json.dumps({
            "access": access, "track_id": track_id, "server_id": server["id"],
        }), encoding="utf-8")

    original = (args.music / "smoke-tone.wav").read_bytes()
    response = call(f"/api/v1/tracks/{track_id}/stream", access=access, headers={"Range": "bytes=5-23"})
    assert response == (206, original[5:24])
    assert call(f"/api/v1/tracks/{track_id}/download", access=access) == (200, original)
    print("Compose smoke test passed" + (" after restart." if args.existing else "."))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["prepare", "verify"])
    parser.add_argument("--music", type=Path, default=Path("music"))
    parser.add_argument("--state", type=Path)
    parser.add_argument("--url", default="http://127.0.0.1:4747")
    parser.add_argument("--existing", action="store_true")
    args = parser.parse_args()
    if args.action == "prepare":
        prepare(args.music)
    elif args.state is None:
        parser.error("--state is required for verify")
    else:
        verify(args)


if __name__ == "__main__":
    main()
