"""Failure tests for the one-request Work client. No network."""
import unittest,sys,time,secrets
from pathlib import Path
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"work"))
import auto

class Probe(unittest.TestCase):
    def setUp(self):
        self.host="https://probe-test.vercel.app"
        self.work=auto.Ed25519PrivateKey.generate()
        self.browser=auto.Ed25519PrivateKey.generate()
        self.ticket=secrets.token_hex(32)
        self.calls=[]
        self.mutate=None
    def send(self,h,body):
        assert h==self.host
        self.calls.append(body["op"])
        if body["op"]=="discover":
            return dict(status="open",ticket=self.ticket,seq=0,expires=int(time.time()*1000)+300000,
                        pub=self.browser.public_key().public_bytes_raw().hex())
        seq=body["seq"]
        nonce=body["nonce"]
        msg=b"shadow-pages-check/v2\0"+bytes([seq])+bytes.fromhex(self.ticket+nonce)
        data=dict(status="signed",seq=seq,nonce=nonce,signature=self.browser.sign(msg).hex())
        if self.mutate:self.mutate(data)
        return data
    def test_rounds(self):
        r=auto.run(self.work,self.host,count=10,send=self.send)
        self.assertTrue(r["verified"])
        self.assertEqual(self.calls,['discover']+['exchange']*10)
    def test_badhost(self):
        for host in ["http://probe.vercel.app","https://probe.vercel.app/more","https://user@wrong.example"]:
            with self.assertRaises(ValueError):auto.run(self.work,host,send=self.send)
        self.assertFalse(self.calls)
    def test_forged(self):
        self.mutate=lambda d:d.update(signature="00"*64)
        with self.assertRaises(auto.InvalidSignature):auto.run(self.work,self.host,send=self.send)
    def test_wrong_challenge(self):
        for change in [dict(nonce='00'*16),dict(seq=2),dict(status='unexpected')]:
            self.mutate=lambda d:d.update(change)
            with self.assertRaises(ValueError):auto.run(self.work,self.host,send=self.send)
    def enhanced(self,failed=False,change=None):
        def send(h,body):
            result=self.send(h,body)
            if body["op"]=="discover":result["checks"]=1
            elif body["seq"]==0:
                state=[1,-1,0,1] if failed else [1,1,1,1]
                ms=[2,3,0,1]
                msg="\n".join(["shadow-gtk-selfcheck/v1",h,self.ticket,"0",body["nonce"],
                                ",".join(map(str,state)),",".join(map(str,ms))])
                result.update(check=dict(state=state,ms=ms),checkSig=self.browser.sign(msg.encode()).hex())
                if failed:result["status"]="selfcheck_failed"
                if change:change(result)
            return result
        return send
    def test_detailed(self):
        r=auto.run(self.work,self.host,count=3,send=self.enhanced(),require_checks=True)
        self.assertTrue(r['selfcheck']['passed'])
        self.assertEqual(r['selfcheck']['steps']['write']['ms'],2)
        self.assertEqual(len(r['rounds']),3)
    def test_checked_failure(self):
        r=auto.run(self.work,self.host,count=3,send=self.enhanced(failed=True))
        self.assertTrue(r['verified'])
        self.assertFalse(r['selfcheck']['passed'])
        self.assertEqual(r['selfcheck']['steps']['version']['status'],'skipped')
        self.assertEqual(len(r['rounds']),1)
    def test_refuse_downgrade(self):
        with self.assertRaises(ValueError):
            auto.run(self.work,self.host,send=self.send,require_checks=True)
        self.assertEqual(self.calls,["discover"])
    def test_refuse_changed_report(self):
        for fn in [lambda d:d["check"]["ms"].__setitem__(1,17),lambda d:d["check"].update(path='not-allowed'),
                   lambda d:d.pop("checkSig"),lambda d:d["check"]["state"].__setitem__(0,True),
                   lambda d:d.update(status="selfcheck_failed")]:
            with self.assertRaises((ValueError,auto.InvalidSignature)):
                auto.run(self.work,self.host,send=self.enhanced(change=fn))
if __name__=='__main__':unittest.main()
