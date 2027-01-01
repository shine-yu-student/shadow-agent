"""Offline onboarding from a clean working directory and independent state."""
import os,sys,tempfile,subprocess,unittest,json,stat,base64
from pathlib import Path
from unittest.mock import patch

root=Path(__file__).resolve().parents[1]
sys.path.insert(0,str(root/"work"))
import text_tools as api

class Pairing(unittest.TestCase):
    def setUp(self):
        self.temp=tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.env=dict(PATH=os.environ["PATH"],HOME=self.temp.name,TMPDIR=self.temp.name)
    def cli(self,*argv,expected=0):
        result=subprocess.run([sys.executable,"-B",api.__file__,*argv],cwd=self.temp.name,env=self.env,
                              text=True,capture_output=True,timeout=10)
        self.assertEqual(result.returncode,expected,result.stderr)
        return json.loads(result.stdout) if result.stdout else None
    def test_admin_format(self):
        a=api.action("admin",file="ab"*16,preset="verify-admin")
        for k,v in (("file","@r1/"+a["file"]),("text","cmd"),("preset","shell"),("more",True),("offset",1)):
            with self.assertRaises(ValueError):api.action(**dict(a,**{k:v}))
        with self.assertRaises(ValueError):api.scoped(a,"r1")
        with self.assertRaises(ValueError):api.batch_actions([a])
    def test_proposal(self):
        draft=["/usr/bin/uname","-r"]
        data=api.proposal_text(draft)
        a=api.action("admin",file="ab"*16,preset="propose",text=data)
        self.assertEqual(json.loads(a["text"]),draft)
        for bad in ([],[None],["uname"],["/usr/bin/../bin/uname"],draft+["a\nb"],draft+["a\u202eb"],draft+[None],draft+["a"*4096]):
            with self.assertRaises(ValueError):api.proposal_text(bad)
        with self.assertRaises(ValueError):api.action(**dict(a,preset="verify-admin"))
        with self.assertRaises(ValueError):api.batch_actions([a])
    def test_programs(self):
        a=api.action("process",file="af"*16,preset="start",text=api.program_text(["python3","file with spaces.py"]))
        self.assertEqual(api.scoped(a,"r2")["file"],"@r2/"+a["file"])
        with self.assertRaises(ValueError):api.batch_actions([a])
        for bad in ([],[""],["a",None],["\0"],["a"]*129,["x"*16384]):
            with self.assertRaises(ValueError):api.program_text(bad)
        for rev in ("","new","x"*64):
            with self.assertRaises(ValueError):api.action("remove",file="project/test.txt",base=rev)
    def test_batch_format(self):
        spec=[{"root":"r2","tool":"write","file":"project/new.py","text":"中文"},
              {"tool":"list"}]
        calls=api.batch_actions(spec,"r1")
        self.assertEqual(calls[0]["file"],"@r2/project/new.py")
        self.assertEqual(calls[1]["file"],"@r1/")
        for invalid in [[],[{}],[{"tool":"batch"}],[{"tool":"list","root":"r0"}],
                        [{"tool":"list","root":"r2/../r1"}],[{"tool":"list"}]*33,
                        [{"tool":"write","file":"project/f.py"}],
                        [{"tool":"write","file":"project/f.py","text":"x","more":True}]]:
            with self.assertRaises(ValueError):api.batch_actions(invalid)
        with self.assertRaises(ValueError):api.batch_frame("x"*(api.FRAME+1))
        with self.assertRaises(ValueError):api.batch_result(spec,calls,[])
    def test_no_prior_configuration(self):
        self.assertTrue(self.cli("doctor")["offline_ok"])
        a=self.cli("pair","--relay","https://A.vercel.app/")
        b=self.cli("--relay","https://relay.example.org","pair")
        self.assertNotEqual(a["fingerprint"],b["fingerprint"])
        for item in [a,b]:
            path=Path(item['state'])
            self.assertEqual(path.parent.parent,Path(self.temp.name))
            self.assertEqual(item["code"][:4],"SA1-")
            key,until,host=api.load_state(path)
            self.assertEqual(host,item["relay"])
            self.assertEqual(item["code"],api.invitation(key,until,host))
            self.assertEqual(len(item["code"]),58)
            raw=base64.urlsafe_b64decode(item["code"][4:]+"==")
            self.assertEqual(raw[:32],key.public_key().public_bytes_raw())
            self.assertNotIn(key.private_bytes_raw(),raw)
            self.assertNotIn(key.private_bytes_raw().hex(),json.dumps(item))
            self.assertNotEqual(item["code"],api.invitation(key,until,"https://test-probe.vercel.app"))
            with self.assertRaisesRegex(ValueError,"Relay mismatch"):
                api.load_state(path,relay="https://different.vercel.app")
            with patch.dict(os.environ,SHADOW_RELAY_URL="https://different.vercel.app"):
                self.assertEqual(api.load_state(path)[2],host)
            if os.name=="posix":
                self.assertEqual(stat.S_IMODE(path.stat().st_mode),0o600)
                self.assertEqual(stat.S_IMODE(path.parent.stat().st_mode),0o700)
            with patch.object(api.time,"time",return_value=until+911):
                self.assertEqual(api.load_state(path)[1],until)
            self.assertTrue(self.cli("--state",str(path),"forget")["local_state_removed"])
            self.assertFalse(path.exists())
    def test_origin_and_legacy_state(self):
        self.assertIsNone(self.cli("doctor")["relay"])
        self.cli("pair",expected=1)
        for bad in ["","https://localhost","https://127.0.0.1","http://test.org","https://site.org:443",
                    "https://site.org//","https://a@b.org","https://hé.org","https://x.org#",
                    "https://ab..xyz","https://site.org?","https://a.org\n","https://x.org/api"]:
            with self.assertRaises(ValueError):
                api.relay_origin(bad)
        self.env["SHADOW_RELAY_URL"]="https://My-Box.vercel.app/"
        info=self.cli("pair")
        path=Path(info["state"])
        self.assertEqual(info['relay'],"https://my-box.vercel.app")
        path.write_bytes(b"SA12"+path.read_bytes()[4:40])
        with self.assertRaisesRegex(ValueError,'Legacy session'):
            api.load_state(path)
        self.assertEqual(api.load_state(path,relay=info["relay"])[2],info["relay"])
        self.cli("--state",str(path),"forget")
    def test_no_global_key_or_other_files(self):
        path=Path(self.temp.name)/'unrelated'
        path.write_bytes(os.urandom(32))
        self.env["WORK_KEY_FILE"]=str(path)
        self.cli("status",expected=2)
        self.cli("--state",str(path),"forget",expected=1)
        self.assertTrue(path.exists())
    @unittest.skipIf(os.name!="posix","POSIX file mode check")
    def test_public_private_state_is_rejected(self):
        path=Path(self.cli("pair","--relay","https://a.vercel.app")["state"])
        path.chmod(0o644)
        with self.assertRaises(ValueError):api.load_state(path)
        path.chmod(0o600)
        api.forget(path)
if __name__=="__main__":unittest.main()
