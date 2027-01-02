"""Offline regression checks for version parsing, scope validation and relay negotiation."""
import sys, io, json, os, httpx, time
from contextlib import redirect_stdout
from unittest.mock import patch
from pathlib import Path
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'skill' / 'scripts'))
import instances as cli
from websockets.sync import client as ws
s = cli.sender
key = s.Ed25519PrivateKey.generate()
host = 'https://relay.example.org'
tests = 0

def expect(ok):
    global tests
    assert ok
    tests += 1

def check(label, scope, status, verified=True):
    with patch.object(s, 'TextSession') as tc:
        ans = tc.return_value.__enter__.return_value
        ans.run.side_effect = [dict(verified=verified, code='ok', exit=0, output=x) for x in [label, json.dumps(scope)]]
        row = cli.inspect_instance('check', ('unit', 'mock', key, time.time() + 20, host))
        expect(row['status'] == status and row['verified'] == (status == 'verified'))
        if status == 'verified' and label != 'Shadow Agent 0.12.0':
            expect(row['scope'] == scope)
        if status != 'verified':
            expect('scope' not in row)
root = {'id': 'r3', 'project': True}
empty = {'hot_folders': True, 'roots': []}
check('Shadow Agent 0.21.0', empty, 'verified')
check('Shadow Agent 0.21.0', empty, 'unconfirmed', False)
for invalid in [{'roots': []}, {'hot_folders': False, 'roots': []}, {'hot_folders': 1, 'roots': []}, {'hot_folders': True}, {'hot_folders': True, 'roots': None}, {'hot_folders': True, 'roots': [root, root]}, {'roots': [{'id': 'r0'}]}, {'roots': [{'id': 'r1', 'build': 1}]}]:
    check('Shadow Agent 0.21.0', invalid, 'unconfirmed')
check('Shadow Agent 0.12.0', None, 'verified')
check('Shadow Agent 0.14.5', {'project': True}, 'verified')

def cli_test(label, positive, mode):
    with patch.object(s, 'load_state', return_value=(key, time.time() + 60, host)), patch.object(s, 'TextSession') as tc, patch.object(sys, 'argv', ['sender', '--state', 'dummy', mode]), redirect_stdout(io.StringIO()) as out:
        cl = tc.return_value.__enter__.return_value
        cl.discover.return_value = {}
        cl.run.return_value = dict(verified=True, code='ok', exit=0, output=label + '\n', roundtrip_ms=4)
        cl.seq = 1
        try:
            s.main()
        except ValueError as e:
            expect(not positive and 'Unexpected device version' in str(e))
        else:
            expect(positive and json.loads(out.getvalue())['version'] == label)
for label in ['Shadow Agent 0.21.0', 'Shadow Agent 0.21.1', 'Shadow Agent 0.22.0', 'Shadow Agent 1.0.0', 'Shadow Agent 1.2.3-rc.1+build.52', 'Shadow Agent 0.100.4']:
    check(label, {'roots': [root]}, 'verified')
    for mode in ('check', 'wait'):
        cli_test(label, True, mode)
for label in ['Shadow Agent 0.11.9', 'Shadow Agent 0.12.0-rc.1', 'Shadow Agent 0.021.0', 'Shadow Agent 1.2.3-03', 'Shadow Agent 0.22', 'Unknown 0.22.0', 'Shadow Agent 0.22.0 junk', 'Shadow Agent 0.22.0\nbad', 'Shadow Agent 0.21.x', '']:
    check(label, empty, 'unsupported_version')
    cli_test(label, False, 'check')
for body in [b'[]', b'"hello"', b'null', b'1', b'true', b'{', b'[' * 1100 + b']' * 1100, b' ' * 4100, b'{"v":12.0,"ws":true}', b'{"v":12,"ws":1}', b'{"v":11,"ws":true}', b'{}', b'{"ws":true}', b'\xff']:
    with patch.dict(os.environ, SHADOW_TRANSPORT='auto'), patch.object(ws, 'connect') as connect, s.TextSession(key, host) as c:
        calls = []

        def handle(req):
            calls.append((req.method, str(req.url)))
            return httpx.Response(200, headers={'content-type': 'application/json'}, content=body if req.method == 'GET' else b'{"v":12,"status":"idle"}')
        c.client.close()
        c.client = httpx.Client(transport=httpx.MockTransport(handle))
        expect(c._post({'op': 'discover'})['status'] == 'idle' and (not connect.called))
        expect(calls == [(m, host + '/api/text/v3') for m in ['GET', 'POST']])
with patch.dict(os.environ, SHADOW_TRANSPORT='auto'), patch.object(ws, 'connect') as connect, s.TextSession(key, host) as c:
    calls = []

    def offer(req):
        calls.append(req.method)
        return httpx.Response(200, json={'v': 12, 'ws': True})
    c.client.close()
    c.client = httpx.Client(transport=httpx.MockTransport(offer))
    connect.return_value.recv.side_effect = TimeoutError
    try:
        c._post({'op': 'call'})
    except ValueError as ex:
        expect('not confirmed' in str(ex))
    else:
        raise AssertionError()
    expect(calls == ['GET'] and connect.return_value.send.call_count == 1)
print(tests, 'assertions passed')
