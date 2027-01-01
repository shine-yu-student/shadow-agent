"""Offline checks for the signed sender. No real key, URL or device required."""
from pathlib import Path
import copy
import secrets
import sys
import unittest

sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"work"))
import text_tools as api

class Tools(unittest.TestCase):
    def test_action_limits(self):
        self.assertEqual(api.action("write",file="draft.txt",base="new",text="x"*4096)["tool"],"write")
        for args in (dict(tool="write",file="input.txt",base="new"),
                     dict(tool="read",file="../result.txt"),
                     dict(tool="write",file="result.txt",base="new",text="雪"*43691),
                     dict(tool="write",file="result.txt",base="new",text="\0"),
                     dict(tool="run",preset="version",file="input.txt"),
                     dict(tool="run",preset="unknown"),dict(tool="delete")):
            with self.assertRaises(ValueError): api.action(**args)
    def test_frames(self):
        for n in [0,1,4097,api.FRAME-1,api.FRAME,api.FRAME+1,api.FRAME*2]:
            for suffix in ["","界","🌕"]:
                text="a"*n+suffix
                data=list(api.frames(api.io.BytesIO(text.encode())))
                self.assertEqual("".join(row[0] for row in data),text)
                self.assertTrue(all(0<len(chunk.encode())<=api.FRAME and more for chunk,more in data[:-1]))
                self.assertFalse(data[-1][1])
    def setUp(self):
        self.key=api.Ed25519PrivateKey.generate()
        self.pub=self.key.public_key()
        self.host="https://test-probe.vercel.app"
        self.request=dict(nonce=secrets.token_hex(16),seq=0,ticket=secrets.token_hex(32),proof=secrets.token_hex(64))
        self.answer=dict(**self.request,op="reply")
        self.request.update(action=api.action("read",file="draft.txt"),op="call")
        self.output="本地文件内容\n"
        self.answer.update(result=dict(output=self.output,rev=api.digest(self.output),exit=-1,ms=12,code="ok",more=False))
        self.sign()
    def sign(self):
        msg=self.request
        r=self.answer["result"]
        raw=api.pack(api.DOMAIN+"answer",self.host,msg["ticket"],msg["seq"],msg["nonce"],msg["proof"],
                     r["code"],r["rev"],r["exit"],r["ms"],str(r["more"]).lower(),api.digest(r["output"]))
        self.answer.update(signature=self.key.sign(raw).hex())
    def verify(self,answer):
        return api.verify_result(self.pub,self.host,self.request,answer)
    def test_signed_result(self):
        self.assertEqual(self.verify(self.answer)["output"],self.output)
        for k,v in [("seq",1),("nonce","00"*16),("extra",0),("proof","00"*64)]:
            with self.assertRaises(ValueError): self.verify(dict(self.answer,**{k:v}))
        for k,v in [("ms",13),("output","changed"),("rev","00"*32),("exit",0)]:
            forged=copy.deepcopy(self.answer)
            forged["result"][k]=v
            with self.assertRaises(api.InvalidSignature): self.verify(forged)
    def test_inconsistent_receipt(self):
        self.answer["result"]["rev"]="00"*32
        self.sign()
        with self.assertRaises(ValueError): self.verify(self.answer)
    def test_reject_wrong_device(self):
        self.pub=api.Ed25519PrivateKey.generate().public_key()
        with self.assertRaises(api.InvalidSignature): self.verify(self.answer)

if __name__=="__main__":
    unittest.main()
