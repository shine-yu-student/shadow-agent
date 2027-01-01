import json
import os
import sys
import unittest
from pathlib import Path
from unittest.mock import patch
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "work"))
import text_tools as t

class FakeWS:
    def __init__(self, bad=False):
        self.bad=bad;self.sent=[];self.closed=False
    def send(self, raw):
        self.sent.append(json.loads(raw))
    def recv(self, timeout):
        return json.dumps({"id": "0"*32 if self.bad else self.sent[-1]["id"],
                           "status": 200, "body": {"v":12,"status":"idle"}})
    def close(self):
        self.closed=True

class TransportTest(unittest.TestCase):
    def test_authenticated_ws_upgrade_and_bound_rpc(self):
        key=Ed25519PrivateKey.generate()
        fake=FakeWS()
        relay="https://relay.example.org"
        with patch.dict(os.environ,{"SHADOW_TRANSPORT":"websocket"}), patch("websockets.sync.client.connect",return_value=fake) as connect:
            with t.TextSession(key,relay) as session:
                self.assertEqual(session._post({"op":"discover"}),{"v":12,"status":"idle"})
                args,kw=connect.call_args
                pub=t.public_hex(key)
                self.assertEqual(args[0],f"wss://relay.example.org/api/text/v3/ws?role=work&work={pub}")
                h=kw["additional_headers"]
                key.public_key().verify(bytes.fromhex(h["X-Shadow-Proof"]),
                    t.pack(t.DOMAIN+"ws",relay,pub,"work",int(h["X-Shadow-At"]),h["X-Shadow-Nonce"]))
                self.assertEqual(fake.sent[0]["auth"],"")
                self.assertEqual(fake.sent[0]["body"],{"op":"discover"})
            self.assertTrue(fake.closed)
    def test_mismatched_response_is_not_replayed(self):
        fake=FakeWS(bad=True)
        with patch.dict(os.environ,{"SHADOW_TRANSPORT":"websocket"}), patch("websockets.sync.client.connect",return_value=fake):
            with t.TextSession(Ed25519PrivateKey.generate(),"https://relay.example.org") as session:
                with self.assertRaises(ValueError):
                    session._post({"op":"call"})
                self.assertEqual(len(fake.sent),1)
    def test_ws_failure_before_action_is_explicit(self):
        with patch.dict(os.environ,{"SHADOW_TRANSPORT":"websocket"}), patch("websockets.sync.client.connect",side_effect=OSError):
            with t.TextSession(Ed25519PrivateKey.generate(),"https://relay.example.org") as session:
                with self.assertRaisesRegex(ValueError,"no action was sent"):
                    session._post({"op":"call"})

if __name__=="__main__":unittest.main()
