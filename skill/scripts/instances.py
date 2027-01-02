"""Read-only checks for explicitly selected Shadow Agent sessions.

Pairing state stays with the original sender. Never search for prior sessions.
Use status to check the relay, check to request signed version and scope.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
import json
from pathlib import Path
import re
import time

import httpx
from cryptography.exceptions import InvalidSignature

import text_tools as sender


class Parser(argparse.ArgumentParser):
    def error(self, message):
        # argparse's default error message can echo a private state path.
        self.exit(2, "Expected status or check, followed by --instance LABEL FINGERPRINT STATE for each session.\n")


def prepare(instances, relay=None):
    """Reject swapped or duplicate assignments before contacting any device."""
    labels, fingerprints, selected = set(), set(), []
    for label, expected, state in instances:
        if not re.fullmatch(r"[\w.-]{1,48}", label) or label.casefold() in labels:
            raise ValueError("invalid_or_duplicate_label")
        if not re.fullmatch(r"[0-9a-f]{12}", expected) or expected in fingerprints:
            raise ValueError("invalid_or_duplicate_fingerprint")
        try:
            key, deadline, host = sender.load_state(Path(state), relay=relay)
        except (OSError, ValueError):
            raise ValueError("invalid_private_state") from None
        if sender.digest(sender.public_hex(key))[:12] != expected:
            raise ValueError("fingerprint_mismatch")
        labels.add(label.casefold())
        fingerprints.add(expected)
        selected.append((label, expected, key, deadline, host))
    return selected


def signed_text(client, preset):
    result = client.run(preset)
    sender.require(result["verified"] is True and result["code"] == "ok" and result["exit"] == 0)
    return result["output"]


def inspect_instance(mode, selection):
    label, fingerprint, key, deadline, host = selection
    base = dict(label=label, fingerprint=fingerprint, relay=host, verified=False)
    try:
        with sender.TextSession(key, host) as client:
            lease = client.discover()
            if mode == "status":
                return dict(base, status="open", **lease)
            version = signed_text(client, "version").strip()
            release = sender.device_version(version)
            if release is None:
                return dict(base, status="unsupported_version")
            # Old single-root versions have no per-root array. Leave their
            # signed scope intact, without guessing missing grants.
            scope = None
            if release >= (0, 13, 0):
                scope = json.loads(signed_text(client, "scope"))
                sender.require(isinstance(scope, dict) and bool(scope))
                if release >= (0, 15, 0):
                    roots = scope.get("roots")
                    # Revoking the last folder leaves a signed session with no file grants.
                    hot = scope.get("hot_folders", False)
                    sender.require(type(hot) is bool and isinstance(roots, list) and (hot or bool(roots)))
                    seen = set()
                    for root in roots:
                        sender.require(isinstance(root, dict))
                        ident = root.get("id")
                        sender.require(isinstance(ident, str) and re.fullmatch(r"r[1-9][0-9]{0,8}", ident)
                                       and ident not in seen)
                        seen.add(ident)
                        for flag in ("project", "remove", "process", "build", "media_directory",
                                     "media_put", "external"):
                            sender.require(flag not in root or type(root[flag]) is bool)
            return dict(label=label, fingerprint=fingerprint, status="verified",
                        relay=host, verified=True, version=version, scope=scope)
    except sender.NotOpen:
        if time.time() < deadline:
            return dict(base, status="waiting", valid_until=sender.utc(deadline))
        return dict(base, status="inactive")
    except InvalidSignature:
        return dict(base, status="invalid_signature")
    except httpx.HTTPError:
        return dict(base, status="network_error")
    except (ValueError, KeyError, TypeError, OSError, RecursionError) as exc:
        code = re.match(r"HTTP (\d{3})\b", str(exc))
        if code:
            return dict(base, status="http_error", http=int(code[1]))
        return dict(base, status="unconfirmed")


def main(argv=None):
    parser = Parser(description=__doc__, allow_abbrev=False)
    parser.add_argument("mode", choices=("status", "check"))
    parser.add_argument("--instance", nargs=3, action="append", required=True,
                        metavar=("LABEL", "FINGERPRINT", "STATE"))
    parser.add_argument("--relay", help="Original relay for pre-0.21 states, or an exact origin check")
    args = parser.parse_args(argv)
    try:
        selected = prepare(args.instance, args.relay)
    except ValueError as exc:
        print(json.dumps({"error": str(exc), "network_checked": False}))
        return 2
    with ThreadPoolExecutor(max_workers=min(4, len(selected))) as pool:
        results = list(pool.map(lambda row: inspect_instance(args.mode, row), selected))
    print(json.dumps({"mode": args.mode, "instances": results}, ensure_ascii=True))
    success = "verified" if args.mode == "check" else "open"
    if any(row["status"] not in (success, "waiting") for row in results):
        return 2
    return 3 if any(row["status"] == "waiting" for row in results) else 0


if __name__ == "__main__":
    raise SystemExit(main())
